package builder

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nekomeowww/rc/envbuild/pkg/feature"
	"github.com/nekomeowww/rc/envbuild/pkg/registry"
	"github.com/nekomeowww/rc/envbuild/pkg/report"

	"al.essio.dev/pkg/shellescape"

	"github.com/nekomeowww/rc/envbuild/pkg/envspec"
	"github.com/nekomeowww/rc/envbuild/pkg/fslayer"
)

const (
	phaseHeadCheck        = "head_check"
	phasePrefetchFeatures = "prefetch_features"
	phaseBuildSteps       = "build_steps"
	phaseBuildCapture     = "build_capture"
	phaseBuildPush        = "build_push"
	phaseTotal            = "total"

	// inPlaceLogTailBytes bounds the output of a failing step kept for status.
	// NOTICE: half of report.MaxTerminationLogBytes, the 4 KiB termination
	// log that carries the tail to the WorkspaceSetupJob status, so the rest
	// of the BuildResult still fits; report.EncodeTerminationLog trims it
	// further when it does not. The full output stays in the container log.
	inPlaceLogTailBytes = 2048
)

// Step is one shell step the in-place builder runs as root in the
// build's own root filesystem.
type Step struct {
	Name   string
	Script string
	// Env holds the variables the step sets on top of the build environment,
	// including resolved secret values, which are never written to disk.
	Env map[string]string
}

// Plan is the ordered list of steps of the system section of an EnvSpec and the
// environment variables the resulting image declares.
type Plan struct {
	Steps    []Step
	ImageEnv map[string]string
}

// PlanSteps turns the system section of spec into ordered shell steps: packages
// first, then features and run layers in their declared order. Overlays are
// built separately, see buildOverlays. Features must
// be pre-fetched, sorted as feature.PrefetchFeatures returns them. secrets maps secret
// IDs referenced by secret env values to their content.
func PlanSteps(spec *envspec.EnvSpec, features []feature.Prepared, secrets map[string][]byte) (*Plan, error) {
	plan := &Plan{
		ImageEnv: map[string]string{},
	}
	if spec.System == nil {
		return plan, nil
	}

	if len(spec.System.Packages) > 0 {
		plan.Steps = append(plan.Steps, Step{
			Name:   "install-packages",
			Script: packagesScript(spec.System.PackageManager, spec.System.Packages),
			Env:    map[string]string{},
		})
	}

	// Features install in dependency order (as feature.PrefetchFeatures sorted
	// them) at the feature slots of the layer list, while each keeps the
	// env of the layer that declared it.
	featureLayerEnv := map[string]map[string]envspec.EnvValue{}
	for _, layer := range spec.System.Layers {
		if layer.Feature != nil {
			featureLayerEnv[layer.Feature.Ref] = layer.Env
		}
	}
	featureCursor := 0
	for i, layer := range spec.System.Layers {
		layerVars := layer.Env
		var pf feature.Prepared
		if layer.Feature != nil {
			if featureCursor >= len(features) {
				return nil, fmt.Errorf("system.layers[%d]: feature %q was not pre-fetched", i, layer.Feature.Ref)
			}
			pf = features[featureCursor]
			featureCursor++
			layerVars = featureLayerEnv[pf.Ref]
		}
		layerEnv, err := resolveStepEnv(mergeEnvMaps(spec.System.Env, layerVars), secrets)
		if err != nil {
			return nil, fmt.Errorf("system.layers[%d]: %w", i, err)
		}
		env := maps.Clone(plan.ImageEnv)
		maps.Copy(env, layerEnv)

		switch {
		case layer.Feature != nil:
			env["_REMOTE_USER"] = DefaultRemoteUser
			env["_REMOTE_USER_HOME"] = DefaultRemoteUserHome
			env["_CONTAINER_USER"] = DefaultRemoteUser
			env["_CONTAINER_USER_HOME"] = DefaultRemoteUserHome
			maps.Copy(env, feature.OptionEnv(pf.Metadata, pf.Options))
			plan.Steps = append(plan.Steps, Step{
				Name:   "install-feature-" + pf.Metadata.ID,
				Script: fmt.Sprintf("cd %s && chmod +x ./install.sh && ./install.sh", shellescape.Quote(pf.Dir)),
				Env:    env,
			})
			// Later steps and the image see the feature's containerEnv, as
			// with ENV in a Dockerfile.
			maps.Copy(plan.ImageEnv, pf.Metadata.ContainerEnv)

		case strings.TrimSpace(layer.Run) != "":
			name := layer.Name
			if name == "" {
				name = fmt.Sprintf("system-run-%d", i)
			}
			plan.Steps = append(plan.Steps, Step{
				Name:   name,
				Script: layer.Run,
				Env:    env,
			})
		}
	}

	return plan, nil
}

// resolveStepEnv resolves literal values and reads secret values by ID.
func resolveStepEnv(env map[string]envspec.EnvValue, secrets map[string][]byte) (map[string]string, error) {
	out := make(map[string]string, len(env))
	for _, k := range sortedKeys(env) {
		v := env[k]
		switch v.Type {
		case envspec.EnvValueTypeSecret:
			value, ok := secrets[v.Value]
			if !ok {
				return nil, fmt.Errorf("missing required build secret %q for %s", v.Value, k)
			}
			out[k] = string(value)
		default:
			out[k] = v.Value
		}
	}

	return out, nil
}

// StepRunner runs one step with the full environment env, writing its output
// to out.
type StepRunner func(ctx context.Context, step Step, env []string, out io.Writer) error

// RegistryClient abstracts OCI registry operations needed by envbuilder so
// production code uses go-containerregistry while unit tests can inject fakes.
type RegistryClient interface {
	// Head checks whether ref exists in the registry and returns its manifest
	// digest (sha256:...) and found=true on hit, or ("", false, nil) on 404.
	Head(ctx context.Context, ref string) (digest string, found bool, err error)

	// ResolveDigest resolves an OCI image reference (tag or digest) to its
	// canonical manifest digest (sha256:...).
	ResolveDigest(ctx context.Context, ref string) (string, error)

	// PullFeatureBlob fetches the Dev Container Feature tar blob and its digest
	// for an OCI feature reference (e.g. ghcr.io/devcontainers/features/go:1).
	PullFeatureBlob(ctx context.Context, ref string) (digest string, blob []byte, err error)
	// ImageLabels returns the labels in the config of the image at ref.
	ImageLabels(ctx context.Context, ref string) (map[string]string, error)
}

// ImagePusher appends a layer to a base image and pushes the result.
type ImagePusher interface {
	AppendAndPush(ctx context.Context, req registry.PushRequest) (digest string, err error)
}

// Options configures the stages of an in-place build.
type Options struct {
	Spec *envspec.EnvSpec
	// LockMode controls how overlay lockfiles resolve.
	LockMode       envspec.LockMode
	RegistryPrefix string
	RepoName       string
	// SetupRepository is the repository prefix built overlays are pushed
	// under, <prefix>/<name>. Defaults to <RegistryPrefix>/setups.
	SetupRepository string
	NoCache         bool
	// CacheScope keeps the artifacts of one scope from being reused by
	// another; see BuildOptions.CacheScope.
	CacheScope string
	Secrets    map[string][]byte

	// Root is the root filesystem the steps change, "/" in a build Pod.
	Root string
	// Skip lists paths under Root that are not captured, such as mount points.
	Skip []string
	// PreparedDir is written by the prepare stage only: pre-fetched
	// features and overlay tools. The run stage reads it and must not be
	// able to write it, because the publish stage trusts it.
	PreparedDir string
	// OutputDir is written by the run stage: caches, activation files, and
	// captured layers. It runs user code as root, so the publish stage reads
	// only fixed regular files from it and never paths recorded in it.
	OutputDir string
	// ToolsDir holds the pixi and proto binaries the prepare stage copies
	// into PreparedDir for building overlays. Defaults to DefaultToolsDir.
	ToolsDir string
	// StepEnv is the environment every step starts from.
	StepEnv []string
	// RunStep runs a step; ShellStepRunner when nil.
	RunStep StepRunner

	ProgressWriter io.Writer
	// LogWriter receives the output of every step.
	LogWriter io.Writer
}

// BuildOutcome is the result of a build: the immutable ResolvedEnv and the
// structured report.BuildResult ready for /dev/termination-log.
type BuildOutcome struct {
	ResolvedEnv envspec.ResolvedEnv
	BuildResult report.BuildResult
	CacheHit    bool
}

// PreparedBuild is what the prepare stage resolves for the later stages.
type PreparedBuild struct {
	BuildKey    string `json:"buildKey,omitempty"`
	ContentHash string `json:"contentHash,omitempty"`
	// BaseRef is the digest-pinned base image.
	BaseRef   string `json:"baseRef,omitempty"`
	EnvRepo   string `json:"envRepo,omitempty"`
	EnvTagRef string `json:"envTagRef,omitempty"`
	// HitDigest is the digest of the artifact the registry already holds.
	HitDigest string `json:"hitDigest,omitempty"`
	// LockMode is how overlay lockfiles resolve in the run stage, which
	// gets no flags of its own for it.
	LockMode       envspec.LockMode   `json:"lockMode,omitempty"`
	Features       []feature.Prepared `json:"features,omitempty"`
	Overlays       []PreparedOverlay  `json:"overlays,omitempty"`
	PhaseDurations map[string]int64   `json:"phaseDurations,omitempty"`
	// Error is why the stage failed; later stages skip their work.
	Error string `json:"error,omitempty"`
}

// SetupRun is what the run stage produced.
type SetupRun struct {
	Steps          []report.BuildStepSummary `json:"steps,omitempty"`
	FailedStep     *report.FailedStepDetail  `json:"failedStep,omitempty"`
	Layer          fslayer.Stats             `json:"layer"`
	ImageEnv       map[string]string         `json:"imageEnv,omitempty"`
	Overlays       []BuiltOverlay            `json:"overlays,omitempty"`
	PhaseDurations map[string]int64          `json:"phaseDurations,omitempty"`
	Error          string                    `json:"error,omitempty"`
	Cancelled      bool                      `json:"cancelled,omitempty"`
}

// NeedsRun reports whether the run stage has anything to build: the
// environment on a registry miss, or an overlay the registry does not hold.
func (p *PreparedBuild) NeedsRun() bool {
	if p.Error != "" {
		return false
	}
	if p.HitDigest == "" {
		return true
	}
	for _, po := range p.Overlays {
		if po.Resolved == nil {
			return true
		}
	}

	return false
}

// Builder builds an EnvSpec by running its steps in the build's own
// root filesystem and pushing what they changed as one layer on the base
// image.
//
// A build Pod runs the stages in separate containers so the user's steps
// never share a container with registry credentials: Prepare and Publish
// talk to the registry, RunSetup runs the steps. Build runs all three in one
// process.
type Builder struct {
	registry RegistryClient
	pusher   ImagePusher
}

// New constructs a Builder.
func New(reg RegistryClient, pusher ImagePusher) *Builder {
	return &Builder{
		registry: reg,
		pusher:   pusher,
	}
}

// Build runs Prepare, RunSetup, and Publish in one process.
func (b *Builder) Build(ctx context.Context, opts Options) (*BuildOutcome, error) {
	if opts.PreparedDir == "" || opts.OutputDir == "" {
		dir, err := os.MkdirTemp("", "rc-setup-*")
		if err != nil {
			return nil, fmt.Errorf("create scratch dir: %w", err)
		}
		defer func() {
			_ = os.RemoveAll(dir)
		}()
		opts.PreparedDir = filepath.Join(dir, "prepared")
		opts.OutputDir = filepath.Join(dir, "output")
	}

	prepared, err := b.Prepare(ctx, opts)
	if err != nil && prepared == nil {
		return nil, err
	}
	var run *SetupRun
	if prepared.NeedsRun() {
		run, _ = RunSetup(ctx, opts, prepared)
	}

	return b.Publish(ctx, opts, prepared, run)
}

// Prepare resolves the base digest and buildKey, looks the artifact up in
// the registry, and on a miss pre-fetches the Dev Container Features into
// opts.PreparedDir. Failures after the spec is valid are recorded in the
// returned PreparedBuild as well as returned.
func (b *Builder) Prepare(ctx context.Context, opts Options) (*PreparedBuild, error) {
	if b == nil || b.registry == nil {
		return nil, errors.New("in-place builder needs a registry client")
	}
	if err := opts.Spec.Validate(); err != nil {
		return nil, fmt.Errorf("validate envspec: %w", err)
	}

	prepared := &PreparedBuild{
		LockMode:       opts.LockMode,
		PhaseDurations: map[string]int64{},
	}
	fail := func(err error) (*PreparedBuild, error) {
		prepared.Error = err.Error()
		return prepared, err
	}

	regPrefix := strings.TrimRight(strings.TrimSpace(opts.RegistryPrefix), "/")
	if regPrefix == "" {
		return fail(errors.New("registryPrefix must not be empty"))
	}
	repoName := opts.RepoName
	if repoName == "" {
		repoName = "default"
	}
	builderVer := Version
	emitter := report.NewProgressEmitter(opts.ProgressWriter, nil)

	baseRef, err := ResolveBaseImageRef(opts.Spec.Base, nil)
	if err != nil {
		return fail(err)
	}
	// NOTICE: the build Pod runs baseRef by tag, so a tag moved between the
	// image pull and this lookup would put the layer on another base. Base
	// tags rarely move within a build; pinning needs the Pod's image digest.
	baseDigest, err := b.registry.ResolveDigest(ctx, baseRef)
	if err != nil {
		return fail(fmt.Errorf("resolve base image digest for %q: %w", baseRef, err))
	}
	buildKey, err := opts.Spec.BuildKey(baseDigest, builderVer)
	if err != nil {
		return fail(fmt.Errorf("compute buildKey: %w", err))
	}
	prepared.BuildKey = scopedKey(buildKey, opts.CacheScope)
	prepared.ContentHash, err = opts.Spec.ContentHash(prepared.BuildKey)
	if err != nil {
		return fail(fmt.Errorf("compute contentHash: %w", err))
	}
	prepared.BaseRef = registry.Repository(baseRef) + "@" + baseDigest
	prepared.EnvRepo = regPrefix + "/envs/" + repoName
	prepared.EnvTagRef = prepared.EnvRepo + ":" + BuildKeyTagPrefix + prepared.BuildKey

	headStart := time.Now()
	hitDigest, hit, err := checkRegistryHead(ctx, b.registry, prepared.EnvTagRef, opts.NoCache, emitter)
	if err == nil {
		setupRepo := opts.SetupRepository
		if strings.TrimSpace(setupRepo) == "" {
			setupRepo = regPrefix + "/setups"
		}
		prepared.Overlays, err = prepareOverlays(ctx, b.registry, opts, setupRepo, builderVer)
	}
	prepared.PhaseDurations[phaseHeadCheck] = time.Since(headStart).Milliseconds()
	if err != nil {
		return fail(err)
	}
	if hit {
		prepared.HitDigest = hitDigest
	}
	if err := copyOverlayTools(prepared.Overlays, opts.ToolsDir, filepath.Join(opts.PreparedDir, "bin")); err != nil {
		return fail(err)
	}
	if hit {
		return prepared, nil
	}

	prepared.Features, err = prefetchFeatures(
		ctx,
		b.registry,
		opts.Spec,
		filepath.Join(opts.PreparedDir, "features"),
		emitter,
		prepared.PhaseDurations,
	)
	if err != nil {
		return fail(err)
	}

	return prepared, nil
}

// RunSetup runs the steps of opts.Spec in place and captures what they
// changed under opts.Root into layers in opts.OutputDir. It needs no
// registry access. Failures are recorded in the returned SetupRun as well
// as returned.
func RunSetup(ctx context.Context, opts Options, prepared *PreparedBuild) (*SetupRun, error) {
	run := &SetupRun{
		PhaseDurations: map[string]int64{},
	}
	fail := func(err error) (*SetupRun, error) {
		run.Error = err.Error()
		run.Cancelled = ctx.Err() != nil
		return run, err
	}
	emitter := report.NewProgressEmitter(opts.ProgressWriter, nil)

	root := opts.Root
	if root == "" {
		root = "/"
	}
	if err := os.MkdirAll(opts.OutputDir, 0o755); err != nil {
		return fail(fmt.Errorf("create output dir: %w", err))
	}
	features, err := copyFeatures(prepared.Features, filepath.Join(opts.OutputDir, "features"))
	if err != nil {
		return fail(err)
	}
	prepared = withFeatures(prepared, features)
	if prepared.HitDigest == "" {
		if err := runEnvironment(ctx, opts, emitter, prepared, root, run); err != nil {
			return fail(err)
		}
	}

	overlaysStart := time.Now()
	err = buildOverlays(ctx, opts, emitter, root, prepared.Overlays, prepared.LockMode, run)
	if len(run.Overlays) > 0 || err != nil {
		run.PhaseDurations[phaseBuildOverlays] = time.Since(overlaysStart).Milliseconds()
	}
	if err != nil {
		return fail(err)
	}

	return run, nil
}

// runEnvironment runs the system section steps in place and captures what they changed
// under root, except the overlays' mount paths, into the environment layer.
func runEnvironment(
	ctx context.Context,
	opts Options,
	emitter *report.ProgressEmitter,
	prepared *PreparedBuild,
	root string,
	run *SetupRun,
) error {
	plan, err := PlanSteps(opts.Spec, prepared.Features, opts.Secrets)
	if err != nil {
		return err
	}
	run.ImageEnv = plan.ImageEnv

	skip := append([]string(nil), opts.Skip...)
	skip = append(skip, skipUnder(root, opts.PreparedDir)...)
	skip = append(skip, skipUnder(root, opts.OutputDir)...)
	for _, po := range prepared.Overlays {
		skip = append(skip, po.MountPath)
	}
	snapOpts := fslayer.Options{
		Root: root,
		Skip: skip,
	}
	before, err := fslayer.Take(snapOpts)
	if err != nil {
		return err
	}

	stepsStart := time.Now()
	err = runSteps(ctx, opts, emitter, plan.Steps, run)
	run.PhaseDurations[phaseBuildSteps] = time.Since(stepsStart).Milliseconds()
	if err != nil {
		return err
	}

	captureStart := time.Now()
	run.Layer, err = captureLayer(snapOpts, before, filepath.Join(opts.OutputDir, envLayerFile))
	run.PhaseDurations[phaseBuildCapture] = time.Since(captureStart).Milliseconds()
	if err != nil {
		return err
	}
	emitter.Emit(report.ProgressEvent{
		Phase:  phaseBuildCapture,
		Status: report.StepStatusCompleted,
		Message: fmt.Sprintf(
			"captured %d changed paths, %d deletions, %d bytes",
			run.Layer.Entries,
			run.Layer.Whiteouts,
			run.Layer.ContentBytes,
		),
		DurationMs: run.PhaseDurations[phaseBuildCapture],
	})

	return nil
}

// Publish turns the results of the earlier stages into the build outcome: a
// failure when a stage failed; otherwise the environment image (the existing
// one on a registry hit, or base + captured layer pushed to the buildKey
// tag) and every overlay, built ones pushed as images of their own.
func (b *Builder) Publish(
	ctx context.Context,
	opts Options,
	prepared *PreparedBuild,
	run *SetupRun,
) (*BuildOutcome, error) {
	phaseDurations := map[string]int64{}
	maps.Copy(phaseDurations, prepared.PhaseDurations)
	result := report.BuildResult{
		PhaseDurations: phaseDurations,
	}
	if run != nil {
		maps.Copy(phaseDurations, run.PhaseDurations)
		result.Steps = run.Steps
		result.FailedStep = run.FailedStep
		result.CacheStats.TotalSteps = len(run.Steps)
	}
	resolved := func(image string) envspec.ResolvedEnv {
		return envspec.ResolvedEnv{
			BuildKey:    prepared.BuildKey,
			ContentHash: prepared.ContentHash,
			Image:       image,
		}
	}
	finish := func(err error) (*BuildOutcome, error) {
		phaseDurations[phaseTotal] = sumDurations(phaseDurations)
		if err == nil {
			result.Phase = report.BuildPhaseSucceeded
			return &BuildOutcome{
				ResolvedEnv: *result.ResolvedEnv,
				BuildResult: result,
				CacheHit:    result.CacheStats.RegistryHeadHit,
			}, nil
		}
		result.Phase = report.BuildPhaseFailed
		if ctx.Err() != nil || (run != nil && run.Cancelled) {
			result.Phase = report.BuildPhaseCancelled
		}
		result.Error = err.Error()
		return &BuildOutcome{
			BuildResult: result,
		}, err
	}

	switch {
	case prepared.Error != "":
		return finish(errors.New(prepared.Error))
	case run != nil && run.Error != "":
		return finish(errors.New(run.Error))
	case run == nil && prepared.NeedsRun():
		return finish(errors.New("setup did not run"))
	}
	if prepared.NeedsRun() && (b == nil || b.pusher == nil) {
		return finish(errors.New("in-place builder needs an image pusher"))
	}

	image := registry.DigestRef(prepared.EnvRepo, prepared.HitDigest)
	if prepared.HitDigest == "" {
		digest, err := b.pushEnvironment(ctx, opts, prepared, run, phaseDurations)
		if err != nil {
			return finish(err)
		}
		image = registry.DigestRef(prepared.EnvRepo, digest)
	}
	overlays, err := b.publishOverlays(ctx, opts, prepared, run, phaseDurations)
	if err != nil {
		return finish(err)
	}
	env := resolved(image)
	env.Overlays = overlays
	result.ResolvedEnv = &env
	result.CacheStats.RegistryHeadHit = !prepared.NeedsRun()

	return finish(nil)
}

// pushEnvironment appends the captured environment layer to the base image
// and pushes it to the buildKey tag.
func (b *Builder) pushEnvironment(
	ctx context.Context,
	opts Options,
	prepared *PreparedBuild,
	run *SetupRun,
	phaseDurations map[string]int64,
) (string, error) {
	workdir := opts.Spec.Runtime.Workdir
	if workdir == "" {
		workdir = envspec.DefaultWorkdir
	}
	pushStart := time.Now()
	digest, err := b.pusher.AppendAndPush(ctx, registry.PushRequest{
		BaseRef:   prepared.BaseRef,
		TargetRef: prepared.EnvTagRef,
		Platform:  ociPlatform(opts.Spec.Platform),
		Layer: func() (io.ReadCloser, error) {
			return OpenOutputFile(opts.OutputDir, envLayerFile)
		},
		Env:        run.ImageEnv,
		User:       fmt.Sprintf("%d:%d", DefaultRemoteUID, DefaultRemoteGID),
		WorkingDir: workdir,
	})
	phaseDurations[phaseBuildPush] = time.Since(pushStart).Milliseconds()
	if err != nil {
		return "", fmt.Errorf("push %s: %w", prepared.EnvTagRef, err)
	}

	return digest, nil
}

func prefetchFeatures(
	ctx context.Context,
	reg RegistryClient,
	spec *envspec.EnvSpec,
	dir string,
	emitter *report.ProgressEmitter,
	phaseDurations map[string]int64,
) ([]feature.Prepared, error) {
	var raw []envspec.DevContainerFeature
	if spec.System != nil {
		for _, layer := range spec.System.Layers {
			if layer.Feature != nil {
				raw = append(raw, *layer.Feature)
			}
		}
	}
	if len(raw) == 0 {
		return nil, nil
	}

	start := time.Now()
	emitter.Emit(report.ProgressEvent{
		Phase:   phasePrefetchFeatures,
		Status:  report.StepStatusStarted,
		Message: fmt.Sprintf("pre-fetching %d dev container feature(s)", len(raw)),
	})
	prepared, err := feature.Prefetch(ctx, reg, raw, dir)
	phaseDurations[phasePrefetchFeatures] = time.Since(start).Milliseconds()
	if err != nil {
		return nil, fmt.Errorf("prefetch dev container features: %w", err)
	}

	return prepared, nil
}

func runSteps(
	ctx context.Context,
	opts Options,
	emitter *report.ProgressEmitter,
	steps []Step,
	run *SetupRun,
) error {
	runStep := opts.RunStep
	if runStep == nil {
		runStep = ShellStepRunner
	}
	logs := opts.LogWriter
	if logs == nil {
		logs = io.Discard
	}

	for _, step := range steps {
		start := time.Now()
		emitter.Emit(report.ProgressEvent{
			Phase:  phaseBuildSteps,
			Step:   step.Name,
			Status: report.StepStatusStarted,
		})
		tail := &tailBuffer{
			limit: inPlaceLogTailBytes,
		}
		// Step output reaches container logs and, for a failing step,
		// the WorkspaceSetupJob status; neither may show secret values.
		out := newRedactor(io.MultiWriter(logs, tail), opts.Secrets)
		err := runStep(ctx, step, stepEnv(opts.StepEnv, step.Env), out)
		if flushErr := out.Flush(); err == nil && flushErr != nil {
			err = flushErr
		}
		summary := report.BuildStepSummary{
			Name:       step.Name,
			Status:     report.StepStatusCompleted,
			DurationMs: time.Since(start).Milliseconds(),
		}
		if err != nil {
			summary.Status = report.StepStatusFailed
			summary.Error = err.Error()
			run.FailedStep = &report.FailedStepDetail{
				Name:    step.Name,
				Error:   err.Error(),
				LogTail: tail.String(),
			}
		}
		run.Steps = append(run.Steps, summary)
		emitter.Emit(report.ProgressEvent{
			Phase:      phaseBuildSteps,
			Step:       step.Name,
			Status:     summary.Status,
			DurationMs: summary.DurationMs,
			Message:    summary.Error,
		})
		if err != nil {
			return fmt.Errorf("step %s: %w", step.Name, err)
		}
	}

	return nil
}

func captureLayer(opts fslayer.Options, before *fslayer.Snapshot, layerPath string) (fslayer.Stats, error) {
	after, err := fslayer.Take(opts)
	if err != nil {
		return fslayer.Stats{}, err
	}
	f, err := os.Create(layerPath)
	if err != nil {
		return fslayer.Stats{}, fmt.Errorf("create layer file: %w", err)
	}
	stats, err := fslayer.WriteLayer(f, after, fslayer.Diff(before, after))
	if closeErr := f.Close(); err == nil && closeErr != nil {
		err = fmt.Errorf("close layer file: %w", closeErr)
	}

	return stats, err
}

// sumDurations adds up the phase durations of all stages, which ran in
// different containers.
func sumDurations(phaseDurations map[string]int64) int64 {
	var total int64
	for k, v := range phaseDurations {
		if k != phaseTotal {
			total += v
		}
	}

	return total
}

// skipUnder returns dir as a path to skip when it lies under root.
func skipUnder(root, dir string) []string {
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil
	}

	return []string{
		rel,
	}
}

// stepEnv returns base with the step's variables set, replacing any
// variable of the same name.
func stepEnv(base []string, env map[string]string) []string {
	out := make([]string, 0, len(base)+len(env))
	for _, kv := range base {
		name, _, _ := strings.Cut(kv, "=")
		if _, ok := env[name]; !ok {
			out = append(out, kv)
		}
	}
	for _, k := range sortedKeys(env) {
		out = append(out, k+"="+env[k])
	}

	return out
}

// checkRegistryHead looks up ref and reports its digest when it exists.
func checkRegistryHead(
	ctx context.Context,
	reg RegistryClient,
	ref string,
	noCache bool,
	emitter *report.ProgressEmitter,
) (string, bool, error) {
	if noCache {
		return "", false, nil
	}
	start := time.Now()
	emitter.Emit(report.ProgressEvent{
		Phase:   phaseHeadCheck,
		Step:    ref,
		Status:  report.StepStatusStarted,
		Message: "checking registry for pre-built artifact",
	})
	digest, found, err := reg.Head(ctx, ref)
	if err != nil {
		return "", false, fmt.Errorf("pre-build HEAD check %q: %w", ref, err)
	}
	if !found || digest == "" {
		return "", false, nil
	}
	emitter.Emit(report.ProgressEvent{
		Phase:      phaseHeadCheck,
		Step:       ref,
		Status:     report.StepStatusCached,
		Cached:     true,
		DurationMs: time.Since(start).Milliseconds(),
		Message:    "registry HEAD cache hit",
	})

	return digest, true, nil
}

// tailBuffer keeps the last limit bytes written to it.
type tailBuffer struct {
	limit int
	buf   []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if over := len(t.buf) - t.limit; over > 0 {
		t.buf = append(t.buf[:0], t.buf[over:]...)
	}

	return len(p), nil
}

func (t *tailBuffer) String() string {
	return string(t.buf)
}
