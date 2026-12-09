package builder

import (
	"cmp"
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

	"github.com/samber/lo"

	"github.com/nekomeowww/rc/enva/pkg/builder/overlays"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/fslayer"
	"github.com/nekomeowww/rc/enva/pkg/fspath"
	"github.com/nekomeowww/rc/enva/pkg/registry"
	"github.com/nekomeowww/rc/enva/pkg/report"
	"github.com/nekomeowww/rc/enva/pkg/utils"
)

const (
	// DefaultToolsDir is where the tools-only image (docker/images/env-tools) is
	// mounted: the pixi, proto, and mise binaries that build overlays and
	// install userSpace tools, and the CA bundle overlays.CABundle. It is
	// distinct from /opt/rc/tools, where envcache mounts toolchain artifacts.
	DefaultToolsDir = "/opt/rc/env-tools"

	// OverlayLabelKey is the OCI image label holding the OverlayLabel of a
	// built overlay.
	OverlayLabelKey = "io.ayaka.rc.setup.v1"
)

// OverlayLabel is stored as JSON in the OverlayLabelKey label of a built
// overlay image, so a later build reusing the image knows its activation.
type OverlayLabel struct {
	SchemaVersion envspec.SchemaVersion   `json:"schemaVersion"`
	Name          string                  `json:"name"`
	Kind          envspec.OverlayKind     `json:"kind"`
	MountPath     string                  `json:"mountPath"`
	Platform      envspec.PlatformSpec    `json:"platform"`
	Activation    *envspec.ActivationSpec `json:"activation,omitempty"`
}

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

// resolveOverlays resolves every overlay of opts.Spec: mounted overlays to
// their image digest, built overlays to their tag under
// opts.SetupRepository and to the image there when the registry holds one.
func (b *Builder) resolveOverlays(ctx context.Context, opts Options) ([]PreparedOverlay, error) {
	out := make([]PreparedOverlay, 0, len(opts.Spec.Overlays))

	for _, ov := range opts.Spec.Overlays {
		po := PreparedOverlay{
			Overlay:   ov,
			MountPath: ov.MountPathOrDefault(),
		}
		resolved := envspec.ResolvedOverlay{
			Name:      ov.Name,
			MountPath: po.MountPath,
			Default:   ov.Default,
		}

		if !ov.Kind.Built() {
			digest, err := b.registry.ResolveDigest(ctx, ov.Ref)
			if err != nil {
				return nil, fmt.Errorf("overlay %s: resolve %q: %w", ov.Name, ov.Ref, err)
			}

			resolved.Image, err = registry.PinDigest(ov.Ref, digest)
			if err != nil {
				return nil, fmt.Errorf("overlay %s: %w", ov.Name, err)
			}

			po.Resolved = &resolved
			out = append(out, po)

			continue
		}

		ob, ok := b.overlayBuilders.Lookup(ov.Kind)
		if !ok {
			// TODO: Build nix overlays as layered /nix/store images once an
			// owner names the slice (see the envspec references).
			return nil, fmt.Errorf("overlay %s: kind %q is not supported yet", ov.Name, ov.Kind)
		}

		tools, err := toolsDigest(opts.ToolsDir, ob.Tools())
		if err != nil {
			return nil, fmt.Errorf("overlay %s: %w", ov.Name, err)
		}

		key, err := ov.ComputeBuildKey(opts.Spec.Platform, Version, tools)
		if err != nil {
			return nil, fmt.Errorf("overlay %s: %w", ov.Name, err)
		}

		repo := path.Join(opts.SetupRepository, ov.Name)

		po.TagRef = repo + ":" + BuildKeyTagPrefix + envspec.ComputeScopedKey(key, opts.CacheScope)

		if !opts.NoCache {
			po.Resolved, err = b.findBuiltOverlay(ctx, repo, po.TagRef, resolved)
			if err != nil {
				return nil, fmt.Errorf("overlay %s: %w", ov.Name, err)
			}
		}

		out = append(out, po)
	}

	return out, nil
}

// findBuiltOverlay returns resolved with the image at tagRef and the
// activation its label records, or nil when the registry holds no image
// there.
func (b *Builder) findBuiltOverlay(
	ctx context.Context,
	repo, tagRef string,
	resolved envspec.ResolvedOverlay,
) (*envspec.ResolvedOverlay, error) {
	digest, found, err := b.registry.Head(ctx, tagRef)
	if err != nil {
		return nil, fmt.Errorf("HEAD %q: %w", tagRef, err)
	}

	if !found {
		return nil, nil
	}

	image, err := registry.PinDigest(repo, digest)
	if err != nil {
		return nil, err
	}

	labels, err := b.registry.FetchImageLabels(ctx, image)
	if err != nil {
		return nil, err
	}

	var label OverlayLabel
	if raw := labels[OverlayLabelKey]; raw != "" {
		err := json.Unmarshal([]byte(raw), &label)
		if err != nil {
			return nil, fmt.Errorf("decode %s label: %w", OverlayLabelKey, err)
		}
	}

	resolved.Image = image
	resolved.Activation = label.Activation

	return &resolved, nil
}

// copyOverlayTools copies the binaries the overlays left to build need
// from srcDir, and the CA bundle caBundle, into dstDir, where the run
// stage, which has another image, finds them.
func (b *Builder) copyOverlayTools(prepared []PreparedOverlay, srcDir, caBundle, dstDir string) error {
	var tools []string

	for _, po := range prepared {
		if po.Resolved != nil {
			continue
		}

		ob, ok := b.overlayBuilders.Lookup(po.Overlay.Kind)
		if !ok {
			return fmt.Errorf("overlay %s: kind %q is not supported yet", po.Overlay.Name, po.Overlay.Kind)
		}

		tools = append(tools, ob.Tools()...)
	}

	if len(tools) == 0 {
		return nil
	}

	slices.Sort(tools)

	err := os.MkdirAll(dstDir, 0o755)
	if err != nil {
		return fmt.Errorf("create tools dir: %w", err)
	}

	for _, tool := range slices.Compact(tools) {
		err := utils.CopyFile(filepath.Join(dstDir, tool), filepath.Join(srcDir, tool), 0o755)
		if err != nil {
			return fmt.Errorf("copy %s: %w", tool, err)
		}
	}

	err = utils.CopyFile(filepath.Join(dstDir, overlays.CABundle), caBundle, 0o644)
	if err != nil {
		return fmt.Errorf("copy CA bundle: %w", err)
	}

	return nil
}

// toolsDigest hashes the binaries tools in toolsDir that build an overlay.
// The enva image pins their versions, so the digest changes exactly when a
// release ships another tool version.
func toolsDigest(toolsDir string, tools []string) (string, error) {
	sorted := slices.Clone(tools)
	slices.Sort(sorted)
	sorted = slices.Compact(sorted)

	sum := sha256.New()

	for _, tool := range sorted {
		f, err := os.Open(filepath.Join(toolsDir, tool))
		if err != nil {
			return "", fmt.Errorf("hash %s: %w", tool, err)
		}

		info, err := f.Stat()
		if err != nil {
			_ = f.Close()
			return "", fmt.Errorf("hash %s: %w", tool, err)
		}

		_, _ = fmt.Fprintf(sum, "%s\x00%d\x00", tool, info.Size())
		n, err := io.Copy(sum, f)
		_ = f.Close()

		if err != nil {
			return "", fmt.Errorf("hash %s: %w", tool, err)
		}

		if n != info.Size() {
			return "", fmt.Errorf("hash %s: size changed while reading (%d != %d)", tool, n, info.Size())
		}
	}

	return hex.EncodeToString(sum.Sum(nil)), nil
}

// writeOverlayFiles writes the overlay's input files into dir, its mount
// path, over what is there.
func writeOverlayFiles(dir string, ov envspec.OverlayRef, files map[string]string) error {
	for _, name := range slices.Sorted(maps.Keys(files)) {
		rel, err := fspath.NewRel(name)
		if err != nil || rel.IsZero() {
			return fmt.Errorf("overlay %s: file name %q: %w", ov.Name, name, cmp.Or(err, fspath.ErrNotLocal))
		}

		p, err := rel.Localize(dir)
		if err != nil {
			return fmt.Errorf("overlay %s: file name %q: %w", ov.Name, name, err)
		}

		err = os.MkdirAll(filepath.Dir(p), 0o755)
		if err != nil {
			return fmt.Errorf("overlay %s: %w", ov.Name, err)
		}

		err = os.WriteFile(p, []byte(files[name]), 0o644)
		if err != nil {
			return fmt.Errorf("overlay %s: write %s: %w", ov.Name, name, err)
		}
	}

	return nil
}

// buildOverlays installs each overlay left to build at its mount path
// under opts.Root and captures the mount path as the overlay's own layer.
// It records the install steps and the built overlays in run.
func (b *Builder) buildOverlays(
	ctx context.Context,
	opts Options,
	progress *report.Progress,
	prepared []PreparedOverlay,
	lockMode envspec.LockMode,
	run *RunResult,
) error {
	toolsDir := filepath.Join(opts.PreparedDir, "bin")

	for _, po := range prepared {
		if po.Resolved != nil {
			continue
		}

		ob, ok := b.overlayBuilders.Lookup(po.Overlay.Kind)
		if !ok {
			return fmt.Errorf("overlay %s: kind %q is not supported yet", po.Overlay.Name, po.Overlay.Kind)
		}

		in := overlays.Input{
			Overlay:    po.Overlay,
			MountPath:  po.MountPath,
			Root:       opts.Root,
			ToolsDir:   toolsDir,
			ScratchDir: opts.OutputDir,
			LockMode:   lockMode,
		}

		// Whatever the base image or a system step left at the mount path
		// is not covered by the overlay key, so it must not reach the
		// overlay image other environments reuse; at runtime the mounted
		// overlay hides it anyway.
		mountPath, err := fspath.NewAbs(po.MountPath)
		if err != nil {
			return fmt.Errorf("overlay %s: mount path %q: %w", po.Overlay.Name, po.MountPath, err)
		}

		dir, err := mountPath.Localize(opts.Root)
		if err != nil {
			return fmt.Errorf("overlay %s: mount path %q: %w", po.Overlay.Name, po.MountPath, err)
		}

		err = os.RemoveAll(dir)
		if err != nil {
			return fmt.Errorf("overlay %s: empty mount path: %w", po.Overlay.Name, err)
		}

		err = writeOverlayFiles(dir, po.Overlay, ob.Files(po.Overlay))
		if err != nil {
			return err
		}

		s := ob.InstallStep(in)
		s.Env = lo.Assign(s.Env, map[string]string{
			"SSL_CERT_FILE": filepath.Join(toolsDir, overlays.CABundle),
		})
		summary, failed, err := runStep(ctx, opts, progress, s)

		run.Steps = append(run.Steps, summary)

		if err != nil {
			run.FailedStep = failed
			return err
		}

		activation, err := ob.ReadActivation(in)
		if err != nil {
			return err
		}

		err = removeDanglingSymlinks(opts.Root, dir)
		if err != nil {
			return fmt.Errorf("overlay %s: %w", po.Overlay.Name, err)
		}

		layerOpts := fslayer.Options{
			Root: dir,
		}

		layerFile := overlayLayerFile(po.Overlay.Name)

		_, err = captureLayer(layerOpts, fslayer.Empty(dir), opts.OutputDir, layerFile)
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

		_, err = os.Stat(target)
		if errors.Is(err, fs.ErrNotExist) {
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
	progress *report.Progress,
	prepared *PrepareResult,
	run *RunResult,
) ([]envspec.ResolvedOverlay, error) {
	var built map[string]BuiltOverlay
	if run != nil {
		built = lo.KeyBy(run.Overlays, func(bo BuiltOverlay) string {
			return bo.Name
		})
	}

	platform := imagePlatform(opts.Spec)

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

		label, err := json.Marshal(OverlayLabel{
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
				OverlayLabelKey: string(label),
			},
			Progress: newPushProgress(progress, report.PhaseBuildOverlaysPush, po.TagRef),
		})
		if err != nil {
			return nil, fmt.Errorf("push overlay %s: %w", po.Overlay.Name, err)
		}

		image, err := registry.PinDigest(po.TagRef, digest)
		if err != nil {
			return nil, fmt.Errorf("overlay %s: %w", po.Overlay.Name, err)
		}

		out = append(out, envspec.ResolvedOverlay{
			Name:       po.Overlay.Name,
			Image:      image,
			MountPath:  po.MountPath,
			Default:    po.Overlay.Default,
			Activation: bo.Activation,
		})
	}

	return out, nil
}
