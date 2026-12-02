package envbuilder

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

	"al.essio.dev/pkg/shellescape"
	ocispecs "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/nekomeowww/rc/pkg/envspec"
	"github.com/nekomeowww/rc/pkg/fslayer"
)

const (
	phaseHeadCheck        = "head_check"
	phasePrefetchFeatures = "prefetch_features"
	phaseBuildSteps       = "build_steps"
	phaseBuildCapture     = "build_capture"
	phaseBuildPush        = "build_push"
	phaseTotal            = "total"

	// inPlaceLogTailBytes bounds the output of a failing step kept for status.
	inPlaceLogTailBytes = 2048
)

// InPlaceStep is one shell step the in-place builder runs as root in the
// build's own root filesystem.
type InPlaceStep struct {
	Name   string
	Script string
	// Env holds the variables the step sets on top of the build environment,
	// including resolved secret values, which are never written to disk.
	Env map[string]string
}

// InPlacePlan is the ordered list of steps of an EnvSpec bake and the
// environment variables the resulting image declares.
type InPlacePlan struct {
	Steps    []InPlaceStep
	ImageEnv map[string]string
}

// PlanInPlace turns the bake of spec into ordered shell steps: packages
// first, then features and run layers in their declared order. Overlays are
// built separately, see buildOverlays. Features must
// be pre-fetched, sorted as PrefetchFeatures returns them. secrets maps secret
// IDs referenced by secret env values to their content.
func PlanInPlace(spec *envspec.EnvSpec, features []PreparedFeature, secrets map[string][]byte) (*InPlacePlan, error) {
	plan := &InPlacePlan{
		ImageEnv: map[string]string{},
	}
	if spec.Bake == nil {
		return plan, nil
	}

	if len(spec.Bake.Packages) > 0 {
		plan.Steps = append(plan.Steps, InPlaceStep{
			Name:   "install-packages",
			Script: packagesScript(spec.Bake.PackageManager, spec.Bake.Packages),
			Env:    map[string]string{},
		})
	}

	featureByRef := make(map[string]PreparedFeature, len(features))
	for _, pf := range features {
		featureByRef[pf.Ref] = pf
	}
	featureCursor := 0
	for i, layer := range spec.Bake.Layers {
		layerEnv, err := resolveStepEnv(mergeEnvMaps(spec.Bake.Env, layer.Env), secrets)
		if err != nil {
			return nil, fmt.Errorf("bake.layers[%d]: %w", i, err)
		}
		env := maps.Clone(plan.ImageEnv)
		maps.Copy(env, layerEnv)

		switch {
		case layer.Feature != nil:
			var pf PreparedFeature
			if featureCursor < len(features) {
				pf = features[featureCursor]
				featureCursor++
			} else if found, ok := featureByRef[layer.Feature.Ref]; ok {
				pf = found
			} else {
				return nil, fmt.Errorf("bake.layers[%d]: feature %q was not pre-fetched", i, layer.Feature.Ref)
			}

			env["_REMOTE_USER"] = DefaultRemoteUser
			env["_REMOTE_USER_HOME"] = DefaultRemoteUserHome
			env["_CONTAINER_USER"] = DefaultRemoteUser
			env["_CONTAINER_USER_HOME"] = DefaultRemoteUserHome
			maps.Copy(env, FeatureOptionEnv(pf.Metadata, pf.Options))
			plan.Steps = append(plan.Steps, InPlaceStep{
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
				name = fmt.Sprintf("bake-run-%d", i)
			}
			plan.Steps = append(plan.Steps, InPlaceStep{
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
type StepRunner func(ctx context.Context, step InPlaceStep, env []string, out io.Writer) error

// PushRequest asks an ImagePusher to append one layer to a base image, apply
// the config changes, and push the result.
type PushRequest struct {
	// BaseRef is the digest-pinned base image (or index) to build on; empty
	// builds a single-layer image, as for an overlay.
	BaseRef string
	// TargetRef is the tag to push.
	TargetRef string
	// Platform selects the base image from an index.
	Platform ocispecs.Platform
	// Layer opens the uncompressed layer tar.
	Layer func() (io.ReadCloser, error)
	// Env is merged over the base image's environment.
	Env map[string]string
	// Labels are added to the image config.
	Labels     map[string]string
	User       string
	WorkingDir string
}

// ImagePusher appends a layer to a base image and pushes the result.
type ImagePusher interface {
	AppendAndPush(ctx context.Context, req PushRequest) (digest string, err error)
}

// InPlaceOptions configures the stages of an in-place build.
type InPlaceOptions struct {
	Spec           *envspec.EnvSpec
	Target         envspec.CompileTarget
	RegistryPrefix string
	RepoName       string
	// SetupRepository is the repository prefix built overlays are pushed
	// under, <prefix>/<name>. Defaults to <RegistryPrefix>/setups.
	SetupRepository string
	BasePresets     map[string]string
	BuilderVersion  string
	NoCache         bool
	Push            bool
	// CacheScope keeps the artifacts of one scope from being reused by
	// another; see BuildOptions.CacheScope.
	CacheScope string
	Secrets    map[string][]byte

	// Root is the root filesystem the steps change, "/" in a build Pod.
	Root string
	// Skip lists paths under Root that are not captured, such as mount points.
	Skip []string
	// ScratchDir holds pre-fetched features, overlay tools, and layers
	// between stages; it is never captured.
	ScratchDir string
	// ToolsDir holds the pixi and proto binaries the prepare stage copies
	// into ScratchDir for building overlays. Defaults to DefaultToolsDir.
	ToolsDir string
	// StepEnv is the environment every step starts from.
	StepEnv []string
	// RunStep runs a step; ShellStepRunner when nil.
	RunStep StepRunner

	ProgressWriter io.Writer
	OnProgress     func(ProgressEvent)
	// LogWriter receives the output of every step.
	LogWriter io.Writer
}

// BuildOutcome is the result of a build: the immutable ResolvedEnv and the
// structured BuildResult ready for /dev/termination-log.
type BuildOutcome struct {
	ResolvedEnv envspec.ResolvedEnv
	BuildResult BuildResult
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
	HitDigest      string            `json:"hitDigest,omitempty"`
	Features       []PreparedFeature `json:"features,omitempty"`
	Overlays       []PreparedOverlay `json:"overlays,omitempty"`
	PhaseDurations map[string]int64  `json:"phaseDurations,omitempty"`
	// Error is why the stage failed; later stages skip their work.
	Error string `json:"error,omitempty"`
}

// SetupRun is what the run stage produced.
type SetupRun struct {
	Steps      []BuildStepSummary `json:"steps,omitempty"`
	FailedStep *FailedStepDetail  `json:"failedStep,omitempty"`
	// LayerPath is the captured uncompressed layer tar.
	LayerPath      string            `json:"layerPath,omitempty"`
	Layer          fslayer.Stats     `json:"layer"`
	ImageEnv       map[string]string `json:"imageEnv,omitempty"`
	Overlays       []BuiltOverlay    `json:"overlays,omitempty"`
	PhaseDurations map[string]int64  `json:"phaseDurations,omitempty"`
	Error          string            `json:"error,omitempty"`
	Cancelled      bool              `json:"cancelled,omitempty"`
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

// InPlaceBuilder builds an EnvSpec by running its steps in the build's own
// root filesystem and pushing what they changed as one layer on the base
// image.
//
// A build Pod runs the stages in separate containers so the user's steps
// never share a container with registry credentials: Prepare and Publish
// talk to the registry, RunSetup runs the steps. Build runs all three in one
// process.
type InPlaceBuilder struct {
	registry RegistryClient
	pusher   ImagePusher
}

// NewInPlaceBuilder constructs an InPlaceBuilder.
func NewInPlaceBuilder(reg RegistryClient, pusher ImagePusher) *InPlaceBuilder {
	return &InPlaceBuilder{
		registry: reg,
		pusher:   pusher,
	}
}

// Build runs Prepare, RunSetup, and Publish in one process.
func (b *InPlaceBuilder) Build(ctx context.Context, opts InPlaceOptions) (*BuildOutcome, error) {
	if opts.ScratchDir == "" {
		dir, err := os.MkdirTemp("", "rc-setup-*")
		if err != nil {
			return nil, fmt.Errorf("create scratch dir: %w", err)
		}
		defer func() {
			_ = os.RemoveAll(dir)
		}()
		opts.ScratchDir = dir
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
// opts.ScratchDir. Failures after the spec is valid are recorded in the
// returned PreparedBuild as well as returned.
func (b *InPlaceBuilder) Prepare(ctx context.Context, opts InPlaceOptions) (*PreparedBuild, error) {
	if b == nil || b.registry == nil {
		return nil, errors.New("in-place builder needs a registry client")
	}
	if err := opts.Spec.Validate(); err != nil {
		return nil, fmt.Errorf("validate envspec: %w", err)
	}

	prepared := &PreparedBuild{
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
	builderVer := opts.BuilderVersion
	if builderVer == "" {
		builderVer = BuilderVersion
	}
	emitter := NewProgressEmitter(opts.ProgressWriter, opts.OnProgress)

	baseRef, err := ResolveBaseImageRef(opts.Spec.Base, opts.BasePresets)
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
	prepared.BaseRef = stripTagAndDigest(baseRef) + "@" + baseDigest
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
	if err := copyOverlayTools(prepared.Overlays, opts.ToolsDir, filepath.Join(opts.ScratchDir, "bin")); err != nil {
		return fail(err)
	}
	if hit {
		return prepared, nil
	}

	prepared.Features, err = prefetchInPlaceFeatures(
		ctx,
		b.registry,
		opts.Spec,
		filepath.Join(opts.ScratchDir, "features"),
		emitter,
		prepared.PhaseDurations,
	)
	if err != nil {
		return fail(err)
	}

	return prepared, nil
}

// RunSetup runs the steps of opts.Spec in place and captures what they
// changed under opts.Root into a layer in opts.ScratchDir. It needs no
// registry access. Failures are recorded in the returned SetupRun as well
// as returned.
func RunSetup(ctx context.Context, opts InPlaceOptions, prepared *PreparedBuild) (*SetupRun, error) {
	run := &SetupRun{
		PhaseDurations: map[string]int64{},
	}
	fail := func(err error) (*SetupRun, error) {
		run.Error = err.Error()
		run.Cancelled = ctx.Err() != nil
		return run, err
	}
	emitter := NewProgressEmitter(opts.ProgressWriter, opts.OnProgress)

	root := opts.Root
	if root == "" {
		root = "/"
	}
	if prepared.HitDigest == "" {
		if err := runEnvironment(ctx, opts, emitter, prepared, root, run); err != nil {
			return fail(err)
		}
	}

	overlaysStart := time.Now()
	err := buildOverlays(ctx, opts, emitter, root, prepared.Overlays, run)
	if len(run.Overlays) > 0 || err != nil {
		run.PhaseDurations[phaseBuildOverlays] = time.Since(overlaysStart).Milliseconds()
	}
	if err != nil {
		return fail(err)
	}

	return run, nil
}

// runEnvironment runs the bake steps in place and captures what they changed
// under root, except the overlays' mount paths, into the environment layer.
func runEnvironment(
	ctx context.Context,
	opts InPlaceOptions,
	emitter *ProgressEmitter,
	prepared *PreparedBuild,
	root string,
	run *SetupRun,
) error {
	plan, err := PlanInPlace(opts.Spec, prepared.Features, opts.Secrets)
	if err != nil {
		return err
	}
	run.ImageEnv = plan.ImageEnv

	skip := append(append([]string(nil), opts.Skip...), skipUnder(root, opts.ScratchDir)...)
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
	err = runInPlaceSteps(ctx, opts, emitter, plan.Steps, run)
	run.PhaseDurations[phaseBuildSteps] = time.Since(stepsStart).Milliseconds()
	if err != nil {
		return err
	}

	captureStart := time.Now()
	run.LayerPath = filepath.Join(opts.ScratchDir, "layer.tar")
	run.Layer, err = captureLayer(snapOpts, before, run.LayerPath)
	run.PhaseDurations[phaseBuildCapture] = time.Since(captureStart).Milliseconds()
	if err != nil {
		return err
	}
	emitter.Emit(ProgressEvent{
		Phase:  phaseBuildCapture,
		Status: StepStatusCompleted,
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
func (b *InPlaceBuilder) Publish(
	ctx context.Context,
	opts InPlaceOptions,
	prepared *PreparedBuild,
	run *SetupRun,
) (*BuildOutcome, error) {
	phaseDurations := map[string]int64{}
	maps.Copy(phaseDurations, prepared.PhaseDurations)
	result := BuildResult{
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
			Runtime:     opts.Spec.Runtime,
		}
	}
	finish := func(err error) (*BuildOutcome, error) {
		phaseDurations[phaseTotal] = sumDurations(phaseDurations)
		if err == nil {
			result.Phase = BuildPhaseSucceeded
			return &BuildOutcome{
				ResolvedEnv: *result.ResolvedEnv,
				BuildResult: result,
				CacheHit:    result.CacheStats.RegistryHeadHit,
			}, nil
		}
		result.Phase = BuildPhaseFailed
		if ctx.Err() != nil || (run != nil && run.Cancelled) {
			result.Phase = BuildPhaseCancelled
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
	if !opts.Push && prepared.NeedsRun() {
		env := resolved(prepared.EnvTagRef)
		result.ResolvedEnv = &env
		return finish(nil)
	}
	if prepared.NeedsRun() && (b == nil || b.pusher == nil) {
		return finish(errors.New("in-place builder needs an image pusher"))
	}

	image := canonicalDigestRef(prepared.EnvRepo, prepared.HitDigest)
	if prepared.HitDigest == "" {
		digest, err := b.pushEnvironment(ctx, opts, prepared, run, phaseDurations)
		if err != nil {
			return finish(err)
		}
		image = canonicalDigestRef(prepared.EnvRepo, digest)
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
func (b *InPlaceBuilder) pushEnvironment(
	ctx context.Context,
	opts InPlaceOptions,
	prepared *PreparedBuild,
	run *SetupRun,
	phaseDurations map[string]int64,
) (string, error) {
	workdir := opts.Spec.Runtime.Workdir
	if workdir == "" {
		workdir = envspec.DefaultWorkdir
	}
	layerPath := run.LayerPath
	pushStart := time.Now()
	digest, err := b.pusher.AppendAndPush(ctx, PushRequest{
		BaseRef:   prepared.BaseRef,
		TargetRef: prepared.EnvTagRef,
		Platform:  resolveOCIPlatform(opts.Spec.Platform, opts.Target),
		Layer: func() (io.ReadCloser, error) {
			return os.Open(layerPath)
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

func prefetchInPlaceFeatures(
	ctx context.Context,
	reg RegistryClient,
	spec *envspec.EnvSpec,
	dir string,
	emitter *ProgressEmitter,
	phaseDurations map[string]int64,
) ([]PreparedFeature, error) {
	var raw []envspec.DevContainerFeature
	if spec.Bake != nil {
		for _, layer := range spec.Bake.Layers {
			if layer.Feature != nil {
				raw = append(raw, *layer.Feature)
			}
		}
	}
	if len(raw) == 0 {
		return nil, nil
	}

	start := time.Now()
	emitter.Emit(ProgressEvent{
		Phase:   phasePrefetchFeatures,
		Status:  StepStatusStarted,
		Message: fmt.Sprintf("pre-fetching %d dev container feature(s)", len(raw)),
	})
	prepared, err := PrefetchFeatures(ctx, reg, raw, dir)
	phaseDurations[phasePrefetchFeatures] = time.Since(start).Milliseconds()
	if err != nil {
		return nil, fmt.Errorf("prefetch dev container features: %w", err)
	}

	return prepared, nil
}

func runInPlaceSteps(
	ctx context.Context,
	opts InPlaceOptions,
	emitter *ProgressEmitter,
	steps []InPlaceStep,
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
		emitter.Emit(ProgressEvent{
			Phase:  phaseBuildSteps,
			Step:   step.Name,
			Status: StepStatusStarted,
		})
		tail := &tailBuffer{
			limit: inPlaceLogTailBytes,
		}
		err := runStep(ctx, step, stepEnv(opts.StepEnv, step.Env), io.MultiWriter(logs, tail))
		summary := BuildStepSummary{
			Name:       step.Name,
			Status:     StepStatusCompleted,
			DurationMs: time.Since(start).Milliseconds(),
		}
		if err != nil {
			summary.Status = StepStatusFailed
			summary.Error = err.Error()
			run.FailedStep = &FailedStepDetail{
				Name:    step.Name,
				Error:   err.Error(),
				LogTail: tail.String(),
			}
		}
		run.Steps = append(run.Steps, summary)
		emitter.Emit(ProgressEvent{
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
	emitter *ProgressEmitter,
) (string, bool, error) {
	if noCache {
		return "", false, nil
	}
	start := time.Now()
	emitter.Emit(ProgressEvent{
		Phase:   phaseHeadCheck,
		Step:    ref,
		Status:  StepStatusStarted,
		Message: "checking registry for pre-built artifact",
	})
	digest, found, err := reg.Head(ctx, ref)
	if err != nil {
		return "", false, fmt.Errorf("pre-build HEAD check %q: %w", ref, err)
	}
	if !found || digest == "" {
		return "", false, nil
	}
	emitter.Emit(ProgressEvent{
		Phase:      phaseHeadCheck,
		Step:       ref,
		Status:     StepStatusCached,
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
