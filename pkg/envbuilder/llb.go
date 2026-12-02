package envbuilder

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"al.essio.dev/pkg/shellescape"
	"github.com/moby/buildkit/client/llb"
	ocispecs "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/nekomeowww/rc/pkg/envspec"
)

const (
	// BuilderVersion identifies this LLB compiler version for buildKey hashing.
	BuilderVersion = "envbuilder/v1"
	// BuildKeyTagPrefix is the OCI tag prefix used for buildKey-addressed artifacts.
	BuildKeyTagPrefix = "bk-"
	// SetupLabelKey is the OCI image label storing serialized SetupLabelPayload metadata.
	SetupLabelKey = "io.ayaka.rc.setup.v1"
	// DefaultSetupMountRoot is the canonical mount root for WorkspaceSetup ImageVolumes.
	DefaultSetupMountRoot = "/opt/rc/setups"
	// DefaultPixiBuilderImage is the default builder image for Pixi overlays.
	DefaultPixiBuilderImage = "ghcr.io/prefix-dev/pixi:latest"
	// DefaultProtoBuilderImage is the default builder image for proto overlays.
	DefaultProtoBuilderImage = "public.ecr.aws/docker/library/debian:bookworm-slim"

	// DefaultRemoteUser is the non-root runtime user expected by Dev Container Features.
	DefaultRemoteUser = "agent"
	// DefaultRemoteUserHome is the home directory of DefaultRemoteUser.
	DefaultRemoteUserHome = "/home/agent"
	// DefaultRemoteUID is the numeric UID of the non-root runtime user.
	DefaultRemoteUID = 1000
	// DefaultRemoteGID is the numeric GID of the non-root runtime user.
	DefaultRemoteGID = 1000

	aptCacheTarget     = "/var/cache/apt"
	aptLibTarget       = "/var/lib/apt"
	rattlerCacheTarget = "/root/.cache/rattler"
	uvCacheTarget      = "/root/.cache/uv"
	protoCacheTarget   = "/root/.cache/proto"
	pkgMgrAPT          = "apt"

	// setupActivationRelPath is the in-overlay path where Pixi activation JSON is emitted.
	setupActivationRelPath = ".rc-activation.json"
)

// SetupLabelPayload is stored as JSON in the OCI image label io.ayaka.rc.setup.v1.
type SetupLabelPayload struct {
	SchemaVersion string                  `json:"schemaVersion"`
	Name          string                  `json:"name"`
	Kind          string                  `json:"kind"`
	MountPath     string                  `json:"mountPath"`
	Platform      envspec.PlatformSpec    `json:"platform"`
	Activation    *envspec.ActivationSpec `json:"activation,omitempty"`
}

// FlattenedOverlayInput provides a compiled overlay LLB state to fold into a
// baked image via COPY --from when CompileTarget.Flatten is true.
type FlattenedOverlayInput struct {
	Overlay    envspec.OverlayRef
	State      llb.State
	MountPath  string
	Activation *envspec.ActivationSpec
	LocalDirs  map[string]string
}

// CompileBakeOptions configures CompileBakeLLB.
type CompileBakeOptions struct {
	BasePresets       map[string]string
	PreparedFeatures  []PreparedFeature
	FlattenedOverlays []FlattenedOverlayInput
	NoCache           bool
	RemoteUser        string
	RemoteUserHome    string
	// CacheScope isolates persistent cache mounts, such as the apt cache,
	// between scopes that must not share them (for example tenants).
	CacheScope string
}

// CompileOverlayOptions configures CompileOverlayLLB.
type CompileOverlayOptions struct {
	LocalContextDir   string
	PixiBuilderImage  string
	ProtoBuilderImage string
	NoCache           bool
	// CacheScope isolates persistent cache mounts; see CompileBakeOptions.
	CacheScope string
}

// CompileResult holds the compiled BuildKit LLB state alongside local mount
// directories, OCI image config metadata, and declared build-time secret IDs.
type CompileResult struct {
	State       llb.State
	LocalDirs   map[string]string
	ImageConfig ocispecs.Image
	SecretIDs   []string
	Activation  *envspec.ActivationSpec
	MountPath   string
}

// CanonicalOverlayMountPath returns overlay.MountPath if explicitly set, or
// /opt/rc/setups/<overlay.Name>.
func CanonicalOverlayMountPath(overlay envspec.OverlayRef) string {
	if strings.TrimSpace(overlay.MountPath) != "" {
		return path.Clean(overlay.MountPath)
	}
	return path.Join(DefaultSetupMountRoot, overlay.Name)
}

// OverlayKey computes the deterministic build deduplication key for an overlay:
// SHA256("envspec.overlay.v1:" + JCS(platform, overlay, lockHash, builderVersion)).
func OverlayKey(
	platform envspec.PlatformSpec,
	overlay envspec.OverlayRef,
	lockHash string,
	builderVersion string,
) (string, error) {
	if strings.TrimSpace(builderVersion) == "" {
		builderVersion = BuilderVersion
	}
	payload := struct {
		Platform       envspec.PlatformSpec `json:"platform"`
		Overlay        envspec.OverlayRef   `json:"overlay"`
		LockHash       string               `json:"lockHash,omitempty"`
		BuilderVersion string               `json:"builderVersion"`
	}{
		Platform:       platform,
		Overlay:        overlay,
		LockHash:       lockHash,
		BuilderVersion: builderVersion,
	}

	canonical, err := envspec.CanonicalizeJSON(payload)
	if err != nil {
		return "", fmt.Errorf("canonicalize overlay key payload: %w", err)
	}
	h := sha256.New()
	_, _ = h.Write([]byte("envspec.overlay.v1:"))
	_, _ = h.Write(canonical)
	return hex.EncodeToString(h.Sum(nil)), nil
}

// CompileBakeLLB compiles an EnvSpec's base image, system packages, Dev
// Container Features, shell run layers, and (when target.Flatten is true)
// overlays into a typed BuildKit LLB graph.
//
// Build-time secrets (EnvValueTypeSecret) are passed SOLELY via llb.AddSecret
// into /run/secrets/<key> with per-command env-prefix protection — never via
// --build-arg, image ENV, or secret-value cache keys.
func CompileBakeLLB(
	spec *envspec.EnvSpec,
	target envspec.CompileTarget,
	opts CompileBakeOptions,
) (*CompileResult, error) {
	if err := spec.Validate(); err != nil {
		return nil, fmt.Errorf("invalid envspec: %w", err)
	}

	baseRef, err := ResolveBaseImageRef(spec.Base, opts.BasePresets)
	if err != nil {
		return nil, err
	}

	ociPlatform := resolveOCIPlatform(spec.Platform, target)
	platKey := scopedMountKey(ociPlatform.OS+"-"+ociPlatform.Architecture, opts.CacheScope)

	remoteUser := opts.RemoteUser
	if remoteUser == "" {
		remoteUser = DefaultRemoteUser
	}
	remoteHome := opts.RemoteUserHome
	if remoteHome == "" {
		remoteHome = DefaultRemoteUserHome
	}

	imageOpts := []llb.ImageOption{
		llb.Platform(ociPlatform),
	}
	state := llb.Image(baseRef, imageOpts...)
	localDirs := make(map[string]string)
	secretIDSet := make(map[string]struct{})
	envMap := make(map[string]string)
	var pathPrepends []string

	if spec.Bake != nil {
		hasPackages := len(spec.Bake.Packages) > 0
		hasFeatures := len(opts.PreparedFeatures) > 0 || bakeHasFeatureLayers(spec.Bake)

		// Apply APT hygiene before any package or feature step so persistent
		// /var/cache/apt mounts are not defeated by Debian's docker-clean hook.
		if (hasPackages || hasFeatures) && shouldApplyAPTHygiene(spec.Bake.PackageManager) {
			state = applyAPTHygieneStep(state, spec.Bake.PackageManager, opts.NoCache)
		}

		if hasPackages {
			state = applyPackagesStep(
				state,
				spec.Bake.PackageManager,
				spec.Bake.Packages,
				platKey,
				opts.NoCache,
			)
		}

		// Index pre-fetched features by ref so we can emit them in topological order
		// while respecting run layers.
		featureByRef := make(map[string]PreparedFeature, len(opts.PreparedFeatures))
		for _, pf := range opts.PreparedFeatures {
			featureByRef[pf.Ref] = pf
		}

		// Collect ordered feature steps if PreparedFeatures was pre-sorted by
		// PrefetchFeatures; emit features in Kahn order at their layer slots.
		featureCursor := 0
		for i, layer := range spec.Bake.Layers {
			mergedEnv := mergeEnvMaps(spec.Bake.Env, layer.Env)

			switch {
			case layer.Feature != nil:
				var pf PreparedFeature
				if featureCursor < len(opts.PreparedFeatures) {
					pf = opts.PreparedFeatures[featureCursor]
					featureCursor++
				} else if found, ok := featureByRef[layer.Feature.Ref]; ok {
					pf = found
				} else {
					return nil, fmt.Errorf(
						"bake.layers[%d]: feature %q was not pre-fetched",
						i,
						layer.Feature.Ref,
					)
				}

				localDirs[pf.LocalName] = pf.Dir
				state = applyFeatureStep(
					state,
					pf,
					mergedEnv,
					platKey,
					remoteUser,
					remoteHome,
					opts.NoCache,
					secretIDSet,
				)

				for _, k := range sortedKeys(pf.Metadata.ContainerEnv) {
					v := pf.Metadata.ContainerEnv[k]
					state = state.AddEnv(k, v)
					envMap[k] = v
				}

			case strings.TrimSpace(layer.Run) != "":
				stepName := layer.Name
				if stepName == "" {
					stepName = fmt.Sprintf("bake-run-%d", i)
				}
				state = applyRunStep(
					state,
					stepName,
					layer.Run,
					mergedEnv,
					platKey,
					opts.NoCache,
					secretIDSet,
				)
			}
		}
	}

	// Flatten mode: fold overlays directly into the baked image via COPY --from.
	if target.Flatten {
		for _, ov := range opts.FlattenedOverlays {
			mountPath := ov.MountPath
			if mountPath == "" {
				mountPath = CanonicalOverlayMountPath(ov.Overlay)
			}
			maps.Copy(localDirs, ov.LocalDirs)
			state = state.File(
				llb.Copy(
					ov.State,
					"/",
					mountPath,
					&llb.CopyInfo{
						CreateDestPath: true,
					},
				),
				llb.WithCustomName("flatten-overlay-"+ov.Overlay.Name),
			)
			if ov.Activation != nil {
				pathPrepends = append(pathPrepends, ov.Activation.PathPrepend...)
				for _, k := range sortedKeys(ov.Activation.Env) {
					envMap[k] = ov.Activation.Env[k]
				}
				if ov.Activation.JupyterPath != "" {
					if existing := envMap["JUPYTER_PATH"]; existing != "" {
						envMap["JUPYTER_PATH"] = existing + ":" + ov.Activation.JupyterPath
					} else {
						envMap["JUPYTER_PATH"] = ov.Activation.JupyterPath
					}
				}
			}
		}
	}

	workdir := spec.Runtime.Workdir
	if workdir == "" {
		workdir = envspec.DefaultWorkdir
	}

	imgCfg := ocispecs.Image{
		Platform: ociPlatform,
		Config: ocispecs.ImageConfig{
			User:       fmt.Sprintf("%d:%d", DefaultRemoteUID, DefaultRemoteGID),
			WorkingDir: workdir,
			Env:        buildOCIEnvSlice(envMap, pathPrepends),
			Labels:     map[string]string{},
		},
	}

	secretIDs := sortedSetKeys(secretIDSet)

	return &CompileResult{
		State:       state,
		LocalDirs:   localDirs,
		ImageConfig: imgCfg,
		SecretIDs:   secretIDs,
	}, nil
}

// CompileOverlayLLB compiles a single relocatable OverlayRef into an immutable
// read-only WorkspaceSetup LLB graph (or references an existing OCI image).
func CompileOverlayLLB(
	overlay envspec.OverlayRef,
	platform envspec.PlatformSpec,
	target envspec.CompileTarget,
	opts CompileOverlayOptions,
) (*CompileResult, error) {
	if strings.TrimSpace(overlay.Name) == "" {
		return nil, errors.New("overlay.name must not be empty")
	}

	mountPath := CanonicalOverlayMountPath(overlay)
	ociPlatform := resolveOCIPlatform(platform, target)
	platKey := scopedMountKey(ociPlatform.OS+"-"+ociPlatform.Architecture, opts.CacheScope)

	switch overlay.Kind {
	case envspec.OverlayKindPixi:
		return compilePixiOverlayLLB(overlay, platform, target, ociPlatform, platKey, mountPath, opts)
	case envspec.OverlayKindProto:
		return compileProtoOverlayLLB(overlay, platform, ociPlatform, platKey, mountPath, opts)
	case envspec.OverlayKindOCI, envspec.OverlayKindWeights:
		return compileOCIOverlayLLB(overlay, ociPlatform, mountPath)
	case envspec.OverlayKindNix:
		// TODO: Implement nix2container-style layered /nix/store ImageVolume
		// builds in V3 (see docs/ai/references/envspec/2026-11-30-rc-envbuilder-setup-operators-spec.md).
		return nil, fmt.Errorf(
			"overlay %q: kind %q is not supported in V1/V2 (deferred to V3)",
			overlay.Name,
			overlay.Kind,
		)
	default:
		return nil, fmt.Errorf("overlay %q: unsupported kind %q", overlay.Name, overlay.Kind)
	}
}

func compilePixiOverlayLLB(
	overlay envspec.OverlayRef,
	platform envspec.PlatformSpec,
	target envspec.CompileTarget,
	ociPlatform ocispecs.Platform,
	platKey string,
	mountPath string,
	opts CompileOverlayOptions,
) (*CompileResult, error) {
	if strings.TrimSpace(opts.LocalContextDir) == "" {
		return nil, fmt.Errorf("pixi overlay %q requires LocalContextDir", overlay.Name)
	}

	builderImg := opts.PixiBuilderImage
	if builderImg == "" {
		builderImg = DefaultPixiBuilderImage
	}

	envName := overlay.EnvName
	if envName == "" {
		envName = "default"
	}

	ctxLocalName := "overlay-ctx-" + overlay.Name
	localDirs := map[string]string{
		ctxLocalName: opts.LocalContextDir,
	}

	lockPath := overlay.LockPath
	if lockPath == "" {
		lockPath = "pixi.lock"
	}

	// Build directly at the constant canonical mount path (/opt/rc/setups/<name>)
	// so hardcoded shebangs match runtime ImageVolume mounts.
	builder := llb.Image(builderImg, llb.Platform(ociPlatform))

	installFlag := "--locked"
	if target.LockMode == envspec.LockModeFrozen {
		installFlag = "--frozen"
	}

	script := buildPixiInstallScript(mountPath, envName, lockPath, overlay.Name, installFlag)

	runOpts := []llb.RunOption{
		llb.Shlexf("sh -ec %s", shellescape.Quote(script)),
		llb.AddMount("/tmp/overlay-ctx", llb.Local(ctxLocalName), llb.Readonly),
		llb.AddMount(
			rattlerCacheTarget,
			llb.Scratch(),
			llb.AsPersistentCacheDir("rc-rattler-cache-"+platKey, llb.CacheMountShared),
		),
		llb.AddMount(
			uvCacheTarget,
			llb.Scratch(),
			llb.AsPersistentCacheDir("rc-uv-cache-"+platKey, llb.CacheMountShared),
		),
		llb.WithCustomName("build-pixi-overlay-" + overlay.Name),
	}
	if opts.NoCache {
		runOpts = append(runOpts, llb.IgnoreCache)
	}

	built := builder.Run(runOpts...).Root()

	// Copy strictly the canonical mountPath contents into a scratch image with
	// root:root (0:0) ownership for read-only ImageVolume mounting.
	scratch := llb.Scratch().File(
		llb.Copy(
			built,
			mountPath,
			"/",
			&llb.CopyInfo{
				CopyDirContentsOnly: true,
				CreateDestPath:      true,
				ChownOpt: &llb.ChownOpt{
					User:  &llb.UserOpt{UID: 0},
					Group: &llb.UserOpt{UID: 0},
				},
			},
		),
		llb.WithCustomName("export-pixi-overlay-"+overlay.Name),
	)

	envBinDir := path.Join(mountPath, ".pixi", "envs", envName, "bin")
	condaPrefix := path.Join(mountPath, ".pixi", "envs", envName)
	jupyterDir := path.Join(mountPath, "share", "jupyter")

	activation := &envspec.ActivationSpec{
		PathPrepend: []string{envBinDir},
		Env: map[string]string{
			"CONDA_PREFIX":      condaPrefix,
			"PIXI_ENVIRONMENT":  envName,
			"PIXI_PROJECT_ROOT": mountPath,
			"SSL_CERT_FILE":     path.Join(condaPrefix, "ssl", "cacert.pem"),
		},
		JupyterPath:   jupyterDir,
		ShellHookPath: path.Join(mountPath, setupActivationRelPath),
	}

	labelBytes, err := json.Marshal(SetupLabelPayload{
		SchemaVersion: envspec.SchemaVersionV1,
		Name:          overlay.Name,
		Kind:          overlay.Kind,
		MountPath:     mountPath,
		Platform:      platform,
		Activation:    activation,
	})
	if err != nil {
		return nil, fmt.Errorf("marshal setup label for overlay %q: %w", overlay.Name, err)
	}

	imgCfg := ocispecs.Image{
		Platform: ociPlatform,
		Config: ocispecs.ImageConfig{
			Labels: map[string]string{
				SetupLabelKey: string(labelBytes),
			},
		},
	}

	return &CompileResult{
		State:       scratch,
		LocalDirs:   localDirs,
		ImageConfig: imgCfg,
		Activation:  activation,
		MountPath:   mountPath,
	}, nil
}

func compileProtoOverlayLLB(
	overlay envspec.OverlayRef,
	platform envspec.PlatformSpec,
	ociPlatform ocispecs.Platform,
	platKey string,
	mountPath string,
	opts CompileOverlayOptions,
) (*CompileResult, error) {
	builderImg := opts.ProtoBuilderImage
	if builderImg == "" {
		builderImg = DefaultProtoBuilderImage
	}

	builder := llb.Image(builderImg, llb.Platform(ociPlatform))
	localDirs := make(map[string]string)

	var runOpts []llb.RunOption
	script := buildProtoInstallScript(mountPath, overlay.LockPath)

	if strings.TrimSpace(opts.LocalContextDir) != "" {
		ctxLocalName := "overlay-ctx-" + overlay.Name
		localDirs[ctxLocalName] = opts.LocalContextDir
		runOpts = append(runOpts, llb.AddMount("/tmp/overlay-ctx", llb.Local(ctxLocalName), llb.Readonly))
	}

	runOpts = append(
		runOpts,
		llb.Shlexf("sh -ec %s", shellescape.Quote(script)),
		llb.AddMount(
			protoCacheTarget,
			llb.Scratch(),
			llb.AsPersistentCacheDir("rc-proto-cache-"+platKey, llb.CacheMountShared),
		),
		llb.WithCustomName("build-proto-overlay-"+overlay.Name),
	)
	if opts.NoCache {
		runOpts = append(runOpts, llb.IgnoreCache)
	}

	built := builder.Run(runOpts...).Root()
	scratch := llb.Scratch().File(
		llb.Copy(
			built,
			mountPath,
			"/",
			&llb.CopyInfo{
				CopyDirContentsOnly: true,
				CreateDestPath:      true,
				ChownOpt: &llb.ChownOpt{
					User:  &llb.UserOpt{UID: 0},
					Group: &llb.UserOpt{UID: 0},
				},
			},
		),
		llb.WithCustomName("export-proto-overlay-"+overlay.Name),
	)

	activation := &envspec.ActivationSpec{
		PathPrepend: []string{
			path.Join(mountPath, "shims"),
			path.Join(mountPath, "bin"),
		},
		Env: map[string]string{
			"PROTO_HOME": mountPath,
		},
	}

	labelBytes, err := json.Marshal(SetupLabelPayload{
		SchemaVersion: envspec.SchemaVersionV1,
		Name:          overlay.Name,
		Kind:          overlay.Kind,
		MountPath:     mountPath,
		Platform:      platform,
		Activation:    activation,
	})
	if err != nil {
		return nil, fmt.Errorf("marshal setup label for overlay %q: %w", overlay.Name, err)
	}

	return &CompileResult{
		State:     scratch,
		LocalDirs: localDirs,
		ImageConfig: ocispecs.Image{
			Platform: ociPlatform,
			Config: ocispecs.ImageConfig{
				Labels: map[string]string{
					SetupLabelKey: string(labelBytes),
				},
			},
		},
		Activation: activation,
		MountPath:  mountPath,
	}, nil
}

func compileOCIOverlayLLB(
	overlay envspec.OverlayRef,
	ociPlatform ocispecs.Platform,
	mountPath string,
) (*CompileResult, error) {
	if strings.TrimSpace(overlay.Ref) == "" {
		return nil, fmt.Errorf("overlay %q (%s) requires ref", overlay.Name, overlay.Kind)
	}
	state := llb.Image(overlay.Ref, llb.Platform(ociPlatform))
	return &CompileResult{
		State: state,
		ImageConfig: ocispecs.Image{
			Platform: ociPlatform,
			Config: ocispecs.ImageConfig{
				Labels: map[string]string{},
			},
		},
		MountPath: mountPath,
	}, nil
}

func applyAPTHygieneStep(state llb.State, pkgMgr string, noCache bool) llb.State {
	var script string
	if pkgMgr == pkgMgrAPT {
		script = `rm -f /etc/apt/apt.conf.d/docker-clean && ` +
			`printf 'Binary::apt::APT::Keep-Downloaded-Packages "true";\n' > /etc/apt/apt.conf.d/keep-cache`
	} else {
		script = `if [ -d /etc/apt/apt.conf.d ]; then ` +
			`rm -f /etc/apt/apt.conf.d/docker-clean && ` +
			`printf 'Binary::apt::APT::Keep-Downloaded-Packages "true";\n' > /etc/apt/apt.conf.d/keep-cache; fi`
	}
	runOpts := []llb.RunOption{
		llb.Shlexf("sh -ec %s", shellescape.Quote(script)),
		llb.WithCustomName("apt-cache-hygiene"),
	}
	if noCache {
		runOpts = append(runOpts, llb.IgnoreCache)
	}
	return state.Run(runOpts...).Root()
}

func applyPackagesStep(
	state llb.State,
	pkgMgr string,
	packages []string,
	platKey string,
	noCache bool,
) llb.State {
	quoted := make([]string, len(packages))
	for i, p := range packages {
		quoted[i] = shellescape.Quote(p)
	}
	pkgList := strings.Join(quoted, " ")

	var script string
	switch pkgMgr {
	case pkgMgrAPT:
		script = fmt.Sprintf(
			"export DEBIAN_FRONTEND=noninteractive && apt-get update && apt-get install -y --no-install-recommends %s",
			pkgList,
		)
	case "apk":
		script = fmt.Sprintf("apk add --no-cache %s", pkgList)
	case "dnf":
		script = fmt.Sprintf("dnf install -y %s && dnf clean all", pkgList)
	case "pacman":
		script = fmt.Sprintf("pacman -Sy --noconfirm %s", pkgList)
	default:
		// auto-detect package manager at build time
		script = fmt.Sprintf(
			`if command -v apt-get >/dev/null 2>&1; then `+
				`export DEBIAN_FRONTEND=noninteractive && apt-get update && apt-get install -y --no-install-recommends %s; `+
				`elif command -v apk >/dev/null 2>&1; then apk add --no-cache %s; `+
				`elif command -v dnf >/dev/null 2>&1; then dnf install -y %s && dnf clean all; `+
				`elif command -v pacman >/dev/null 2>&1; then pacman -Sy --noconfirm %s; `+
				`else echo "no supported package manager found" >&2; exit 1; fi`,
			pkgList,
			pkgList,
			pkgList,
			pkgList,
		)
	}

	runOpts := append(
		standardCacheMounts(platKey),
		llb.Shlexf("sh -ec %s", shellescape.Quote(script)),
		llb.WithCustomName("install-packages"),
	)
	if noCache {
		runOpts = append(runOpts, llb.IgnoreCache)
	}
	return state.Run(runOpts...).Root()
}

func applyFeatureStep(
	state llb.State,
	pf PreparedFeature,
	layerEnv map[string]envspec.EnvValue,
	platKey string,
	remoteUser string,
	remoteHome string,
	noCache bool,
	secretIDSet map[string]struct{},
) llb.State {
	mountTarget := "/tmp/build-features/" + sanitizeFeatureMountID(pf.Metadata.ID)

	// NOTICE: Dev Container Feature bind-mounts MUST be read-write (do NOT pass
	// llb.Readonly) because many upstream install.sh scripts chmod or create
	// temp files inside their feature directory. BuildKit ephemeral bind-mounts
	// discard writes after the RUN step, leaving LEFTOVERS_FOUND=0 in final
	// image layers (verified in docs/ai/references/envspec/2026-11-30-imagevolume-and-buildkit-evidence.md).
	runOpts := append(
		standardCacheMounts(platKey),
		llb.AddMount(mountTarget, llb.Local(pf.LocalName)),
		llb.AddEnv("_REMOTE_USER", remoteUser),
		llb.AddEnv("_REMOTE_USER_HOME", remoteHome),
		llb.AddEnv("_CONTAINER_USER", remoteUser),
		llb.AddEnv("_CONTAINER_USER_HOME", remoteHome),
		llb.WithCustomName("install-feature-"+pf.Metadata.ID),
	)

	optEnv := FeatureOptionEnv(pf.Metadata, pf.Options)
	for _, k := range sortedKeys(optEnv) {
		runOpts = append(runOpts, llb.AddEnv(k, optEnv[k]))
	}

	secretKeys, literalOpts := splitEnvOptions(layerEnv, secretIDSet)
	runOpts = append(runOpts, literalOpts...)

	baseCmd := fmt.Sprintf("cd %s && chmod +x ./install.sh && ./install.sh", shellescape.Quote(mountTarget))
	wrappedCmd := wrapCommandWithSecrets(baseCmd, secretKeys)
	runOpts = append(runOpts, llb.Shlexf("sh -ec %s", shellescape.Quote(wrappedCmd)))

	if noCache {
		runOpts = append(runOpts, llb.IgnoreCache)
	}
	return state.Run(runOpts...).Root()
}

func applyRunStep(
	state llb.State,
	stepName string,
	command string,
	layerEnv map[string]envspec.EnvValue,
	platKey string,
	noCache bool,
	secretIDSet map[string]struct{},
) llb.State {
	runOpts := append(
		standardCacheMounts(platKey),
		llb.WithCustomName(stepName),
	)

	secretKeys, envOpts := splitEnvOptions(layerEnv, secretIDSet)
	runOpts = append(runOpts, envOpts...)

	wrappedCmd := wrapCommandWithSecrets(command, secretKeys)
	runOpts = append(runOpts, llb.Shlexf("sh -ec %s", shellescape.Quote(wrappedCmd)))

	if noCache {
		runOpts = append(runOpts, llb.IgnoreCache)
	}
	return state.Run(runOpts...).Root()
}

// splitEnvOptions converts literal EnvValues into per-step llb.AddEnv options
// and secret EnvValues strictly into llb.AddSecret (/run/secrets/<key>) mounts.
// Secret values are NEVER placed in image ENV, --build-arg, or cache keys.
func splitEnvOptions(
	env map[string]envspec.EnvValue,
	secretIDSet map[string]struct{},
) ([]string, []llb.RunOption) {
	if len(env) == 0 {
		return nil, nil
	}

	var secretKeys []string
	opts := make([]llb.RunOption, 0, len(env))
	for _, k := range sortedKeys(env) {
		v := env[k]
		switch v.Type {
		case envspec.EnvValueTypeLiteral:
			opts = append(opts, llb.AddEnv(k, v.Value))
		case envspec.EnvValueTypeSecret:
			secretID := v.Value
			secretIDSet[secretID] = struct{}{}
			secretKeys = append(secretKeys, k)
			opts = append(
				opts,
				llb.AddSecret(
					path.Join("/run/secrets", k),
					llb.SecretID(secretID),
					llb.SecretFileOpt(0, 0, 0o400),
				),
			)
		}
	}
	return secretKeys, opts
}

// wrapCommandWithSecrets loads each BuildKit secret from /run/secrets/<key>
// into an env-prefix-scoped shell variable for the command, ensuring the secret
// is never persisted to image ENV or shell history.
func wrapCommandWithSecrets(command string, secretKeys []string) string {
	if len(secretKeys) == 0 {
		return command
	}
	var sb strings.Builder
	for _, k := range secretKeys {
		// Read secret file into a local variable without echoing or persisting.
		fmt.Fprintf(
			&sb,
			"if [ -f /run/secrets/%s ]; then export %s=\"$(cat /run/secrets/%s)\"; fi\n",
			k,
			k,
			k,
		)
	}
	sb.WriteString(command)
	return sb.String()
}

func standardCacheMounts(platKey string) []llb.RunOption {
	return []llb.RunOption{
		llb.AddMount(
			aptCacheTarget,
			llb.Scratch(),
			llb.AsPersistentCacheDir("rc-apt-cache-"+platKey, llb.CacheMountLocked),
		),
		llb.AddMount(
			aptLibTarget,
			llb.Scratch(),
			llb.AsPersistentCacheDir("rc-apt-lib-"+platKey, llb.CacheMountLocked),
		),
		llb.AddMount(
			rattlerCacheTarget,
			llb.Scratch(),
			llb.AsPersistentCacheDir("rc-rattler-cache-"+platKey, llb.CacheMountShared),
		),
		llb.AddMount(
			uvCacheTarget,
			llb.Scratch(),
			llb.AsPersistentCacheDir("rc-uv-cache-"+platKey, llb.CacheMountShared),
		),
	}
}

func buildPixiInstallScript(
	mountPath string,
	envName string,
	lockPath string,
	overlayName string,
	installFlag string,
) string {
	qMount := shellescape.Quote(mountPath)
	qEnv := shellescape.Quote(envName)
	qLock := shellescape.Quote(lockPath)
	qName := shellescape.Quote(overlayName)
	qActFile := shellescape.Quote(path.Join(mountPath, setupActivationRelPath))

	return fmt.Sprintf(`set -eu
mkdir -p %s
cp -a /tmp/overlay-ctx/. %s/
cd %s
if [ -f %s ]; then
  pixi install %s -e %s
else
  pixi install -e %s
fi
# Clean dangling symlinks so read-only ImageVolume mounts never fail traversal.
find %s -xtype l -delete || true
# Pre-evaluate pixi shell-hook --as-is -s bash (executing etc/conda/activate.d/*.sh)
# and capture the resulting environment diff into .rc-activation.json.
pixi shell-hook --as-is -s bash -e %s > %s.hook.sh
env -i PATH="/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin" \
  bash -c 'set -a; . "$1"; env -0' _ %s.hook.sh | \
  python3 -c '
import json, os, sys
raw = sys.stdin.buffer.read().split(b"\0")
env = {}
for item in raw:
    if b"=" in item:
        k, v = item.split(b"=", 1)
        ks, vs = k.decode("utf-8", "surrogateescape"), v.decode("utf-8", "surrogateescape")
        if ks not in ("PWD", "SHLVL", "_"):
            env[ks] = vs
with open(sys.argv[1], "w", encoding="utf-8") as f:
    json.dump({"env": env}, f, sort_keys=True)
' %s 2>/dev/null || true
rm -f %s.hook.sh
# Emit Jupyter kernelspec when ipykernel is present in the environment.
ENV_PY="%s/.pixi/envs/%s/bin/python"
if [ -x "$ENV_PY" ] && "$ENV_PY" -c "import ipykernel" >/dev/null 2>&1; then
  KERNEL_DIR="%s/share/jupyter/kernels/%s"
  mkdir -p "$KERNEL_DIR"
  "$ENV_PY" -c '
import json, os, sys
kernel_dir, env_py, name, mount_path, act_path = sys.argv[1:6]
env_vars = {}
if os.path.exists(act_path):
    with open(act_path, "r", encoding="utf-8") as f:
        env_vars = json.load(f).get("env", {})
spec = {
    "argv": [env_py, "-m", "ipykernel_launcher", "-f", "{connection_file}"],
    "display_name": name,
    "language": "python",
    "env": env_vars,
}
with open(os.path.join(kernel_dir, "kernel.json"), "w", encoding="utf-8") as f:
    json.dump(spec, f, indent=2, sort_keys=True)
' "$KERNEL_DIR" "$ENV_PY" %s %s %s
fi
# Normalize ownership (0:0) and permissions (dirs 0755, exec 0755, files 0644).
chown -R 0:0 %s
find %s -type d -exec chmod 0755 {} +
find %s -type f -perm /111 -exec chmod 0755 {} +
find %s -type f ! -perm /111 -exec chmod 0644 {} +
`,
		qMount, qMount, qMount,
		qLock, installFlag, qEnv, qEnv,
		qMount,
		qEnv, qMount, qMount, qActFile, qMount,
		mountPath, envName,
		mountPath, overlayName,
		qName, qMount, qActFile,
		qMount, qMount, qMount, qMount,
	)
}

func buildProtoInstallScript(mountPath, lockPath string) string {
	qMount := shellescape.Quote(mountPath)
	qLock := shellescape.Quote(lockPath)
	return fmt.Sprintf(`set -eu
export PROTO_HOME=%s
mkdir -p "$PROTO_HOME"
if [ -d /tmp/overlay-ctx ]; then
  cp -a /tmp/overlay-ctx/. "$PROTO_HOME/"
fi
cd "$PROTO_HOME"
if command -v proto >/dev/null 2>&1; then
  if [ -n %s ] && [ -f %s ]; then
    proto install
  fi
fi
find "$PROTO_HOME" -xtype l -delete || true
chown -R 0:0 "$PROTO_HOME"
find "$PROTO_HOME" -type d -exec chmod 0755 {} +
find "$PROTO_HOME" -type f -perm /111 -exec chmod 0755 {} +
find "$PROTO_HOME" -type f ! -perm /111 -exec chmod 0644 {} +
`, qMount, qLock, qLock)
}

// ResolveBaseImageRef returns the image reference an EnvSpec builds on: its
// base image, or the presets entry for its base preset.
func ResolveBaseImageRef(base envspec.BaseSpec, presets map[string]string) (string, error) {
	if strings.TrimSpace(base.Image) != "" {
		return strings.TrimSpace(base.Image), nil
	}
	if strings.TrimSpace(base.Preset) != "" {
		if presets != nil {
			if img, ok := presets[base.Preset]; ok && strings.TrimSpace(img) != "" {
				return strings.TrimSpace(img), nil
			}
		}
		return "", fmt.Errorf("base preset %q not found in BasePresets catalog", base.Preset)
	}
	return "", errors.New("base must specify either image or preset")
}

func resolveOCIPlatform(p envspec.PlatformSpec, target envspec.CompileTarget) ocispecs.Platform {
	osName := target.OS
	if osName == "" {
		osName = p.OS
	}
	archName := target.Arch
	if archName == "" {
		archName = p.Arch
	}
	return ocispecs.Platform{
		OS:           osName,
		Architecture: archName,
	}
}

func shouldApplyAPTHygiene(pkgMgr string) bool {
	return pkgMgr == "" || pkgMgr == envspec.PackageManagerAuto || pkgMgr == pkgMgrAPT
}

func bakeHasFeatureLayers(b *envspec.BakeSpec) bool {
	for _, l := range b.Layers {
		if l.Feature != nil {
			return true
		}
	}
	return false
}

func mergeEnvMaps(
	base map[string]envspec.EnvValue,
	override map[string]envspec.EnvValue,
) map[string]envspec.EnvValue {
	if len(base) == 0 && len(override) == 0 {
		return nil
	}
	out := make(map[string]envspec.EnvValue, len(base)+len(override))
	maps.Copy(out, base)
	maps.Copy(out, override)
	return out
}

func buildOCIEnvSlice(envMap map[string]string, pathPrepends []string) []string {
	merged := make(map[string]string, len(envMap)+1)
	maps.Copy(merged, envMap)
	if len(pathPrepends) > 0 {
		basePath := merged["PATH"]
		if basePath == "" {
			basePath = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
		}
		merged["PATH"] = strings.Join(pathPrepends, ":") + ":" + basePath
	}

	keys := sortedKeys(merged)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+merged[k])
	}
	return out
}

func sanitizeFeatureMountID(id string) string {
	var sb strings.Builder
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			sb.WriteRune(r)
		} else {
			sb.WriteByte('-')
		}
	}
	if sb.Len() == 0 {
		return "feature"
	}
	return sb.String()
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func sortedSetKeys(m map[string]struct{}) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
