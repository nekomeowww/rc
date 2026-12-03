package builder

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nekomeowww/rc/envbuild/pkg/registry"
	"github.com/nekomeowww/rc/envbuild/pkg/report"
	"github.com/nekomeowww/rc/envbuild/pkg/toolchains/pixi"

	"al.essio.dev/pkg/shellescape"

	"github.com/nekomeowww/rc/envbuild/pkg/envspec"
	"github.com/nekomeowww/rc/envbuild/pkg/fslayer"
)

const (
	// DefaultToolsDir is where the envbuild image keeps the pixi and proto
	// binaries that build overlays.
	DefaultToolsDir = "/usr/local/libexec/envbuild"

	toolPixi      = "pixi"
	toolProto     = "proto"
	toolProtoShim = "proto-shim"
	// overlayCABundle is the CA bundle next to the tools. The static pixi
	// and proto binaries read only the system store or SSL_CERT_FILE, and
	// base images such as ubuntu ship no CA certificates.
	overlayCABundle = "ca-certificates.crt"

	phaseBuildOverlays = "build_overlays"
)

// PreparedOverlay is an overlay as the prepare stage resolved it.
type PreparedOverlay struct {
	Overlay   envspec.OverlayRef `json:"overlay"`
	MountPath string             `json:"mountPath"`
	// TagRef is where a built overlay is pushed, <setups>/<name>:bk-<key>.
	TagRef string `json:"tagRef,omitempty"`
	// Resolved is set when nothing needs building: the image of an oci or
	// weights overlay, or a built overlay the registry already holds.
	Resolved *envspec.ResolvedOverlay `json:"resolved,omitempty"`
}

// BuiltOverlay is an overlay the run stage built. Its layer is the fixed
// file overlayLayerFile(Name) in the output dir.
type BuiltOverlay struct {
	Name       string                  `json:"name"`
	Activation *envspec.ActivationSpec `json:"activation,omitempty"`
}

// prepareOverlays resolves every overlay of spec: oci and weights overlays
// to their image digest, built overlays to an existing image when the
// registry holds one.
func prepareOverlays(
	ctx context.Context,
	reg RegistryClient,
	opts Options,
	setupRepo string,
	builderVer string,
) ([]PreparedOverlay, error) {
	out := make([]PreparedOverlay, 0, len(opts.Spec.Overlays))
	for _, ov := range opts.Spec.Overlays {
		po := PreparedOverlay{
			Overlay:   ov,
			MountPath: CanonicalOverlayMountPath(ov),
		}
		resolved := envspec.ResolvedOverlay{
			Name:      ov.Name,
			MountPath: po.MountPath,
			Default:   ov.Default,
		}

		switch ov.Kind {
		case envspec.OverlayKindOCI, envspec.OverlayKindWeights:
			digest, err := reg.ResolveDigest(ctx, ov.Ref)
			if err != nil {
				return nil, fmt.Errorf("overlay %s: resolve %q: %w", ov.Name, ov.Ref, err)
			}
			resolved.Image = registry.Repository(ov.Ref) + "@" + digest
			po.Resolved = &resolved

		case envspec.OverlayKindPixi, envspec.OverlayKindProto:
			tools, err := overlayToolsDigest(opts.ToolsDir, ov.Kind)
			if err != nil {
				return nil, fmt.Errorf("overlay %s: %w", ov.Name, err)
			}
			key, err := OverlayKey(opts.Spec.Platform, ov, builderVer, tools)
			if err != nil {
				return nil, fmt.Errorf("overlay %s: %w", ov.Name, err)
			}
			repo := strings.TrimRight(setupRepo, "/") + "/" + ov.Name
			po.TagRef = repo + ":" + BuildKeyTagPrefix + scopedKey(key, opts.CacheScope)
			if opts.NoCache {
				break
			}
			digest, found, err := reg.Head(ctx, po.TagRef)
			if err != nil {
				return nil, fmt.Errorf("overlay %s: HEAD %q: %w", ov.Name, po.TagRef, err)
			}
			if !found {
				break
			}
			labels, err := reg.ImageLabels(ctx, repo+"@"+digest)
			if err != nil {
				return nil, fmt.Errorf("overlay %s: %w", ov.Name, err)
			}
			var label SetupLabelPayload
			if raw := labels[SetupLabelKey]; raw != "" {
				if err := json.Unmarshal([]byte(raw), &label); err != nil {
					return nil, fmt.Errorf("overlay %s: decode %s label: %w", ov.Name, SetupLabelKey, err)
				}
			}
			resolved.Image = repo + "@" + digest
			resolved.Activation = label.Activation
			po.Resolved = &resolved

		default:
			// TODO: Build nix overlays as layered /nix/store images once an
			// owner names the slice (see the envspec references).
			return nil, fmt.Errorf("overlay %s: kind %q is not supported yet", ov.Name, ov.Kind)
		}
		out = append(out, po)
	}

	return out, nil
}

// copyOverlayTools copies the binaries the overlays left to build need from
// srcDir into dstDir, where the run stage, which has another image, finds them.
func copyOverlayTools(overlays []PreparedOverlay, srcDir, dstDir string) error {
	needed := map[string]struct{}{}
	for _, po := range overlays {
		if po.Resolved == nil {
			needed[overlayTool(po.Overlay.Kind)] = struct{}{}
			if po.Overlay.Kind == envspec.OverlayKindProto {
				needed[toolProtoShim] = struct{}{}
			}
		}
	}
	if len(needed) == 0 {
		return nil
	}
	needed[overlayCABundle] = struct{}{}
	if srcDir == "" {
		srcDir = DefaultToolsDir
	}
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return fmt.Errorf("create tools dir: %w", err)
	}
	for _, tool := range slices.Sorted(maps.Keys(needed)) {
		if err := copyExecutable(filepath.Join(srcDir, tool), filepath.Join(dstDir, tool)); err != nil {
			return fmt.Errorf("copy %s: %w", tool, err)
		}
	}

	return nil
}

func copyExecutable(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() {
		_ = in.Close()
	}()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}

	return out.Close()
}

// overlayToolsDigest hashes the binaries in toolsDir that build an overlay of
// kind. The envbuild image pins their versions, so the digest changes exactly
// when a release ships another tool version.
func overlayToolsDigest(toolsDir string, kind envspec.OverlayKind) (string, error) {
	if toolsDir == "" {
		toolsDir = DefaultToolsDir
	}
	tools := []string{overlayTool(kind)}
	if kind == envspec.OverlayKindProto {
		tools = append(tools, toolProtoShim)
	}
	sum := sha256.New()
	for _, tool := range tools {
		f, err := os.Open(filepath.Join(toolsDir, tool))
		if err != nil {
			return "", fmt.Errorf("hash %s: %w", tool, err)
		}
		_, _ = io.WriteString(sum, tool+"\x00")
		_, err = io.Copy(sum, f)
		_ = f.Close()
		if err != nil {
			return "", fmt.Errorf("hash %s: %w", tool, err)
		}
	}

	return hex.EncodeToString(sum.Sum(nil)), nil
}

func overlayTool(kind envspec.OverlayKind) string {
	if kind == envspec.OverlayKindProto {
		return toolProto
	}

	return toolPixi
}

// overlayStep returns the step that installs an overlay at its mount path,
// whose files are already written there.
func overlayStep(po PreparedOverlay, toolsDir, scratch string, lockMode envspec.LockMode) Step {
	ov := po.Overlay
	mount := po.MountPath
	step := Step{
		Name: "overlay-" + ov.Name,
		Env: map[string]string{
			"SSL_CERT_FILE": filepath.Join(toolsDir, overlayCABundle),
		},
	}

	if ov.Kind == envspec.OverlayKindProto {
		step.Env["PROTO_HOME"] = mount
		// NOTICE: proto creates tool shims only when proto-shim is in
		// $PROTO_HOME/bin (proto 0.64.1: "Unable to create shims as the
		// proto-shim binary cannot be found").
		// Remove when: a proto release creates shims without it there;
		// recheck when bumping PROTO_VERSION in images/envbuild/Dockerfile.
		step.Script = fmt.Sprintf(
			"cd %s\nmkdir -p bin && cp %s bin/%s\n%s install",
			shellescape.Quote(mount),
			shellescape.Quote(filepath.Join(toolsDir, toolProtoShim)),
			toolProtoShim,
			shellescape.Quote(filepath.Join(toolsDir, toolProto)),
		)
		return step
	}

	// Keep pixi's caches out of the overlay and the environment layer.
	step.Env["PIXI_HOME"] = filepath.Join(scratch, "pixi-home")
	step.Env["PIXI_CACHE_DIR"] = filepath.Join(scratch, "cache", "pixi")
	step.Env["RATTLER_CACHE_DIR"] = filepath.Join(scratch, "cache", "rattler")
	pixiBin := shellescape.Quote(filepath.Join(toolsDir, toolPixi))
	manifest := shellescape.Quote(path.Join(mount, pixi.ManifestFile))
	env := shellescape.Quote(pixiEnvName(ov))
	flag := ""
	if _, ok := ov.Files[pixiLockPath(ov)]; ok {
		flag = " --locked"
		if lockMode == envspec.LockModeFrozen {
			flag = " --frozen"
		}
	}
	step.Script = fmt.Sprintf(
		"cd %s\n%s install%s -e %s --manifest-path %s\n%s shell-hook --json -e %s --manifest-path %s > %s",
		shellescape.Quote(mount),
		pixiBin,
		flag,
		env,
		manifest,
		pixiBin,
		env,
		manifest,
		shellescape.Quote(activationFile(scratch, ov.Name)),
	)

	return step
}

// pixiBuildOnlyEnv lists shell-hook variables that describe the build, not
// the environment: PATH is the build's PATH with the environment's bin
// prepended (the Workspace gets the prepend instead), PIXI_EXE names the
// pixi binary of the build, and the rest mark an interactive pixi shell.
//
// NOTICE: every other shell-hook variable reaches the Workspace. Recheck
// this list against `pixi shell-hook --json` output when bumping
// PIXI_VERSION in images/envbuild/Dockerfile.
var pixiBuildOnlyEnv = map[string]struct{}{
	"PATH":          {},
	"PIXI_EXE":      {},
	"PIXI_IN_SHELL": {},
	"PIXI_PROMPT":   {},
}

func pixiEnvName(ov envspec.OverlayRef) string {
	if ov.EnvName != "" {
		return ov.EnvName
	}

	return "default"
}

func pixiLockPath(ov envspec.OverlayRef) string {
	if ov.LockPath != "" {
		return ov.LockPath
	}

	return pixi.LockFile
}

func activationFile(scratch, name string) string {
	return filepath.Join(scratch, "activation-"+name+".json")
}

// writeOverlayFiles writes the inputs of an overlay into its mount path under
// root. A lockfile with another name is also written as pixi.lock, where
// pixi looks for it.
// writeOverlayFiles empties the mount path and writes the overlay's input
// files there. Whatever the base image or a system step left at the mount path
// is not covered by the overlay key, so it must not reach the overlay image
// other environments reuse; at runtime the mounted overlay hides it anyway.
func writeOverlayFiles(root string, po PreparedOverlay) error {
	dir := filepath.Join(root, filepath.FromSlash(po.MountPath))
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("overlay %s: empty mount path: %w", po.Overlay.Name, err)
	}
	files := po.Overlay.Files
	if po.Overlay.Kind == envspec.OverlayKindPixi {
		if lock, ok := files[pixiLockPath(po.Overlay)]; ok && pixiLockPath(po.Overlay) != pixi.LockFile {
			files = maps.Clone(files)
			files[pixi.LockFile] = lock
		}
	}
	for _, name := range sortedKeys(files) {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return fmt.Errorf("overlay %s: %w", po.Overlay.Name, err)
		}
		if err := os.WriteFile(p, []byte(files[name]), 0o644); err != nil {
			return fmt.Errorf("overlay %s: write %s: %w", po.Overlay.Name, name, err)
		}
	}

	return nil
}

// overlayActivation returns how a Workspace activates a built overlay whose
// mount path is installed under root.
func overlayActivation(root string, po PreparedOverlay, scratch string) (*envspec.ActivationSpec, error) {
	mount := po.MountPath
	if po.Overlay.Kind == envspec.OverlayKindProto {
		// bin links each tool's primary binary only; companions such as npm
		// live in the tool's own bin, which proto otherwise reaches through
		// shims that need the proto binary at runtime.
		// WORKAROUND: put every tools/<tool>/<version>/bin on PATH.
		// Root cause: the Workspace has no proto binary for the shims.
		// Reference: the $PROTO_HOME/tools layout of the proto that
		// images/envbuild/Dockerfile pins (PROTO_VERSION).
		// Remove when: the overlay ships a proto that its shims can run.
		toolBins, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(mount), "tools", "*", "*", "bin"))
		if err != nil {
			return nil, fmt.Errorf("overlay %s: list tool directories: %w", po.Overlay.Name, err)
		}
		pathPrepend := []string{
			path.Join(mount, "bin"),
		}
		for _, dir := range toolBins {
			rel, err := filepath.Rel(root, dir)
			if err != nil {
				return nil, err
			}
			pathPrepend = append(pathPrepend, "/"+filepath.ToSlash(rel))
		}

		return &envspec.ActivationSpec{
			PathPrepend: pathPrepend,
			Env: map[string]string{
				"PROTO_HOME": mount,
			},
		}, nil
	}

	raw, err := os.ReadFile(activationFile(scratch, po.Overlay.Name))
	if err != nil {
		return nil, fmt.Errorf("overlay %s: read pixi shell-hook output: %w", po.Overlay.Name, err)
	}
	var hook struct {
		EnvironmentVariables map[string]string `json:"environment_variables"`
	}
	if err := json.Unmarshal(raw, &hook); err != nil {
		return nil, fmt.Errorf("overlay %s: decode pixi shell-hook output: %w", po.Overlay.Name, err)
	}
	env := map[string]string{}
	for k, v := range hook.EnvironmentVariables {
		if _, buildOnly := pixiBuildOnlyEnv[k]; !buildOnly {
			env[k] = v
		}
	}

	return &envspec.ActivationSpec{
		PathPrepend: []string{
			path.Join(mount, ".pixi", "envs", pixiEnvName(po.Overlay), "bin"),
		},
		Env: env,
	}, nil
}

// buildOverlays installs each overlay left to build at its mount path and
// captures the mount path as the overlay's own layer.
func buildOverlays(
	ctx context.Context,
	opts Options,
	emitter *report.ProgressEmitter,
	root string,
	overlays []PreparedOverlay,
	lockMode envspec.LockMode,
	run *SetupRun,
) error {
	toolsDir := filepath.Join(opts.PreparedDir, "bin")
	for _, po := range overlays {
		if po.Resolved != nil {
			continue
		}
		if err := writeOverlayFiles(root, po); err != nil {
			return err
		}
		step := overlayStep(po, toolsDir, opts.OutputDir, lockMode)
		if err := runSteps(ctx, opts, emitter, []Step{step}, run); err != nil {
			return err
		}
		activation, err := overlayActivation(root, po, opts.OutputDir)
		if err != nil {
			return err
		}

		dir := filepath.Join(root, filepath.FromSlash(po.MountPath))
		if err := removeDanglingSymlinks(root, dir); err != nil {
			return fmt.Errorf("overlay %s: %w", po.Overlay.Name, err)
		}
		after, err := fslayer.Take(fslayer.Options{
			Root: dir,
		})
		if err != nil {
			return err
		}
		layerPath := filepath.Join(opts.OutputDir, overlayLayerFile(po.Overlay.Name))
		f, err := os.Create(layerPath)
		if err != nil {
			return fmt.Errorf("create overlay layer: %w", err)
		}
		_, err = fslayer.WriteLayer(f, after, fslayer.Diff(fslayer.Empty(dir), after))
		if closeErr := f.Close(); err == nil && closeErr != nil {
			err = closeErr
		}
		if err != nil {
			return fmt.Errorf("overlay %s: capture: %w", po.Overlay.Name, err)
		}
		run.Overlays = append(run.Overlays, BuiltOverlay{
			Name:       po.Overlay.Name,
			Activation: activation,
		})
	}

	return nil
}

// removeDanglingSymlinks deletes symlinks under dir whose target does not
// exist, so a read-only mount of the overlay never fails while it is
// traversed. Absolute targets are resolved against root.
func removeDanglingSymlinks(root, dir string) error {
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink == 0 {
			return nil
		}
		target, err := os.Readlink(p)
		if err != nil {
			return err
		}
		if filepath.IsAbs(target) {
			target = filepath.Join(root, target)
		} else {
			target = filepath.Join(filepath.Dir(p), target)
		}
		if _, err := os.Stat(target); errors.Is(err, fs.ErrNotExist) {
			return os.Remove(p)
		}

		return nil
	})
}

// publishOverlays pushes the built overlays as images of their own and
// returns every overlay of the build as resolved.
func (b *Builder) publishOverlays(
	ctx context.Context,
	opts Options,
	prepared *PreparedBuild,
	run *SetupRun,
	phaseDurations map[string]int64,
) ([]envspec.ResolvedOverlay, error) {
	built := map[string]BuiltOverlay{}
	if run != nil {
		for _, bo := range run.Overlays {
			built[bo.Name] = bo
		}
	}

	start := time.Now()
	defer func() {
		if len(built) > 0 {
			phaseDurations[phaseBuildOverlays+"_push"] = time.Since(start).Milliseconds()
		}
	}()
	platform := opts.Spec.Platform.OCI()
	out := make([]envspec.ResolvedOverlay, 0, len(prepared.Overlays))
	for _, po := range prepared.Overlays {
		if po.Resolved != nil {
			out = append(out, *po.Resolved)
			continue
		}
		bo, ok := built[po.Overlay.Name]
		if !ok {
			return nil, fmt.Errorf("overlay %s was not built", po.Overlay.Name)
		}
		label, err := json.Marshal(SetupLabelPayload{
			SchemaVersion: envspec.SchemaVersionV1,
			Name:          po.Overlay.Name,
			Kind:          po.Overlay.Kind,
			MountPath:     po.MountPath,
			Platform:      opts.Spec.Platform,
			Activation:    bo.Activation,
		})
		if err != nil {
			return nil, fmt.Errorf("overlay %s: encode label: %w", po.Overlay.Name, err)
		}
		layerFile := overlayLayerFile(po.Overlay.Name)
		digest, err := b.pusher.AppendAndPush(ctx, registry.PushRequest{
			TargetRef: po.TagRef,
			Platform:  platform,
			Layer: func() (io.ReadCloser, error) {
				return OpenOutputFile(opts.OutputDir, layerFile)
			},
			Labels: map[string]string{
				SetupLabelKey: string(label),
			},
		})
		if err != nil {
			return nil, fmt.Errorf("push overlay %s: %w", po.Overlay.Name, err)
		}
		out = append(out, envspec.ResolvedOverlay{
			Name:       po.Overlay.Name,
			Image:      registry.Repository(po.TagRef) + "@" + digest,
			MountPath:  po.MountPath,
			Default:    po.Overlay.Default,
			Activation: bo.Activation,
		})
	}

	return out, nil
}
