package builder

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/types"

	"github.com/nekomeowww/rc/enva/pkg/builder/overlays"
	"github.com/nekomeowww/rc/enva/pkg/builder/step"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/feature"
	"github.com/nekomeowww/rc/enva/pkg/fslayer"
	"github.com/nekomeowww/rc/enva/pkg/registry"
	"github.com/nekomeowww/rc/enva/pkg/report"
	"github.com/nekomeowww/rc/enva/pkg/utils"
)

const (
	// failedStepLogTailBytes bounds the output of a failing step kept for
	// status.
	// NOTICE: half of report.MaxTerminationLogBytes, the 4 KiB termination
	// log that carries the tail to the WorkspaceSetupJob status, so the rest
	// of the BuildResult still fits; report.EncodeTerminationLog trims it
	// further when it does not. The full output stays in the container log.
	failedStepLogTailBytes = 2048

	// pushProgressInterval is the least time between two progress events
	// of one push.
	pushProgressInterval = time.Second
)

// StepRunner runs one step with the full environment env, writing its output
// to out.
type StepRunner func(ctx context.Context, s step.Step, env []string, out io.Writer) error

// RegistryClient abstracts OCI registry operations needed by enva so
// production code uses go-containerregistry while unit tests can inject fakes.
type RegistryClient interface {
	// Head checks whether ref exists in the registry and returns its manifest
	// digest (sha256:...) and found=true on hit, or ("", false, nil) on 404.
	Head(ctx context.Context, ref string) (digest string, found bool, err error)

	// ResolveDigest resolves an OCI image reference (tag or digest) to its
	// canonical manifest digest (sha256:...).
	ResolveDigest(ctx context.Context, ref string) (string, error)

	// PullLayer returns the layer of mediaType of the OCI artifact at ref,
	// such as a Dev Container Feature (ghcr.io/devcontainers/features/go:1).
	PullLayer(ctx context.Context, ref string, mediaType types.MediaType) (v1.Layer, error)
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
	// another; see envspec.ComputeScopedKey.
	CacheScope string
	Secrets    map[string][]byte

	// Root is the root filesystem the steps change, "/" in a build Pod.
	Root string
	// Skip lists paths under Root that are not captured, such as mount points.
	Skip []string
	// PreparedDir is written by the prepare stage only: fetched features
	// and overlay tools. The run stage reads it and must not be able to
	// write it, because the publish stage trusts it.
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
	// RunStep runs a step; RunShellStep when nil.
	RunStep StepRunner

	ProgressWriter io.Writer
	// LogWriter receives the output of every step.
	LogWriter io.Writer
}

// PublishResult is the result of a build: the immutable ResolvedEnv and the
// structured report.BuildResult ready for /dev/termination-log.
type PublishResult struct {
	ResolvedEnv envspec.ResolvedEnv
	BuildResult report.BuildResult
	CacheHit    bool
}

// PrepareResult is what the prepare stage resolves for the later stages.
type PrepareResult struct {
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
	LockMode       envspec.LockMode       `json:"lockMode,omitempty"`
	Features       []feature.Prepared     `json:"features,omitempty"`
	Overlays       []PreparedOverlay      `json:"overlays,omitempty"`
	PhaseDurations map[report.Phase]int64 `json:"phaseDurations,omitempty"`
	// Error is why the stage failed; later stages skip their work.
	Error string `json:"error,omitempty"`
}

// RunResult is what the run stage produced.
type RunResult struct {
	Steps          []report.BuildStepSummary `json:"steps,omitempty"`
	FailedStep     *report.FailedStep        `json:"failedStep,omitempty"`
	Layer          fslayer.Stats             `json:"layer"`
	ImageEnv       map[string]string         `json:"imageEnv,omitempty"`
	Overlays       []BuiltOverlay            `json:"overlays,omitempty"`
	PhaseDurations map[report.Phase]int64    `json:"phaseDurations,omitempty"`
	Error          string                    `json:"error,omitempty"`
	Cancelled      bool                      `json:"cancelled,omitempty"`
}

// NeedsRun reports whether the run stage has anything to build: the
// environment on a registry miss, or an overlay the registry does not hold.
func (p *PrepareResult) NeedsRun() bool {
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
// talk to the registry, Run runs the steps. Build runs all three in one
// process.
type Builder struct {
	registry        RegistryClient
	pusher          ImagePusher
	overlayRegistry *overlays.Registry
}

// New constructs a Builder that builds overlays with the builders under
// enva/pkg/builder/overlays. Run needs neither reg nor pusher.
func New(reg RegistryClient, pusher ImagePusher) *Builder {
	return &Builder{
		registry:        reg,
		pusher:          pusher,
		overlayRegistry: newOverlayRegistry(),
	}
}

// Build runs Prepare, Run, and Publish in one process.
func (b *Builder) Build(ctx context.Context, opts Options) (*PublishResult, error) {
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
	var run *RunResult
	if prepared.NeedsRun() {
		run, _ = b.Run(ctx, opts, prepared)
	}

	return b.Publish(ctx, opts, prepared, run)
}

// Prepare resolves the base digest and buildKey, looks the artifact up in
// the registry, and on a miss fetches the Dev Container Features into
// opts.PreparedDir. Failures after the spec is valid are recorded in the
// returned PrepareResult as well as returned.
func (b *Builder) Prepare(ctx context.Context, opts Options) (*PrepareResult, error) {
	if b == nil || b.registry == nil {
		return nil, errors.New("in-place builder needs a registry client")
	}
	if err := opts.Spec.Validate(); err != nil {
		return nil, fmt.Errorf("validate envspec: %w", err)
	}

	prepared := &PrepareResult{
		LockMode:       opts.LockMode,
		PhaseDurations: map[report.Phase]int64{},
	}
	fail := func(err error) (*PrepareResult, error) {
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
	progress := report.NewProgress(opts.ProgressWriter)

	baseRef, err := opts.Spec.Base.ResolveImageRef(nil)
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
	buildKey, err := opts.Spec.ComputeBuildKey(baseDigest, Version)
	if err != nil {
		return fail(fmt.Errorf("compute buildKey: %w", err))
	}
	prepared.BuildKey = envspec.ComputeScopedKey(buildKey, opts.CacheScope)
	prepared.ContentHash, err = opts.Spec.ComputeContentHash(prepared.BuildKey)
	if err != nil {
		return fail(fmt.Errorf("compute contentHash: %w", err))
	}
	prepared.BaseRef, err = registry.PinDigest(baseRef, baseDigest)
	if err != nil {
		return fail(err)
	}
	prepared.EnvRepo = regPrefix + "/envs/" + repoName
	prepared.EnvTagRef = prepared.EnvRepo + ":" + BuildKeyTagPrefix + prepared.BuildKey

	headStart := time.Now()
	hitDigest, hit, err := checkRegistryHead(ctx, b.registry, prepared.EnvTagRef, opts.NoCache, progress)
	if err == nil {
		setupRepo := opts.SetupRepository
		if strings.TrimSpace(setupRepo) == "" {
			setupRepo = regPrefix + "/setups"
		}
		prepared.Overlays, err = b.prepareOverlays(ctx, opts, setupRepo)
	}
	prepared.PhaseDurations[report.PhaseHeadCheck] = time.Since(headStart).Milliseconds()
	if err != nil {
		return fail(err)
	}
	if hit {
		prepared.HitDigest = hitDigest
	}
	if err := b.copyOverlayTools(prepared.Overlays, opts.ToolsDir, filepath.Join(opts.PreparedDir, "bin")); err != nil {
		return fail(err)
	}
	if hit {
		return prepared, nil
	}

	prepared.Features, err = fetchFeatures(
		ctx,
		b.registry,
		opts.Spec,
		filepath.Join(opts.PreparedDir, "features"),
		progress,
		prepared.PhaseDurations,
	)
	if err != nil {
		return fail(err)
	}

	return prepared, nil
}

// Run runs the steps of opts.Spec in place and captures what they changed
// under opts.Root into layers in opts.OutputDir. It needs no registry
// access. Failures are recorded in the returned RunResult as well as
// returned.
func (b *Builder) Run(ctx context.Context, opts Options, prepared *PrepareResult) (*RunResult, error) {
	run := &RunResult{
		PhaseDurations: map[report.Phase]int64{},
	}
	fail := func(err error) (*RunResult, error) {
		run.Error = err.Error()
		run.Cancelled = ctx.Err() != nil
		return run, err
	}
	progress := report.NewProgress(opts.ProgressWriter)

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
		if err := runEnvironment(ctx, opts, progress, prepared, root, run); err != nil {
			return fail(err)
		}
	}

	overlaysStart := time.Now()
	err = b.buildOverlays(ctx, opts, progress, root, prepared.Overlays, prepared.LockMode, run)
	if len(run.Overlays) > 0 || err != nil {
		run.PhaseDurations[report.PhaseBuildOverlays] = time.Since(overlaysStart).Milliseconds()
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
	progress *report.Progress,
	prepared *PrepareResult,
	root string,
	run *RunResult,
) error {
	plan, err := NewSystemPlan(opts.Spec, prepared.Features, opts.Secrets)
	if err != nil {
		return err
	}
	run.ImageEnv = plan.ImageEnv

	skip := slices.Clone(opts.Skip)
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
	err = runSteps(ctx, opts, progress, plan.Steps, run)
	run.PhaseDurations[report.PhaseBuildSteps] = time.Since(stepsStart).Milliseconds()
	if err != nil {
		return err
	}

	captureStart := time.Now()
	run.Layer, err = captureLayer(snapOpts, before, opts.OutputDir, envLayerFile)
	captureDuration := time.Since(captureStart)
	run.PhaseDurations[report.PhaseBuildCapture] = captureDuration.Milliseconds()
	if err != nil {
		return err
	}
	progress.Emit(report.ProgressEvent{
		Phase:  report.PhaseBuildCapture,
		Status: report.StepStatusCompleted,
		Message: fmt.Sprintf(
			"captured %d changed paths, %d deletions, %d bytes",
			run.Layer.Entries,
			run.Layer.Whiteouts,
			run.Layer.ContentBytes,
		),
		Duration: captureDuration,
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
	prepared *PrepareResult,
	run *RunResult,
) (*PublishResult, error) {
	phaseDurations := maps.Clone(prepared.PhaseDurations)
	if phaseDurations == nil {
		phaseDurations = map[report.Phase]int64{}
	}
	result := report.BuildResult{
		PhaseDurations: phaseDurations,
	}
	if run != nil {
		maps.Copy(phaseDurations, run.PhaseDurations)
		result.Steps = run.Steps
		result.FailedStep = run.FailedStep
		result.CacheStats.TotalSteps = len(run.Steps)
	}
	progress := report.NewProgress(opts.ProgressWriter)
	finish := func(err error) (*PublishResult, error) {
		phaseDurations[report.PhaseTotal] = sumDurations(phaseDurations)
		if err == nil {
			result.Outcome = report.OutcomeSucceeded
			return &PublishResult{
				ResolvedEnv: *result.ResolvedEnv,
				BuildResult: result,
				CacheHit:    result.CacheStats.RegistryHeadHit,
			}, nil
		}
		result.Outcome = report.OutcomeFailed
		if ctx.Err() != nil || (run != nil && run.Cancelled) {
			result.Outcome = report.OutcomeCancelled
		}
		result.Error = err.Error()
		return &PublishResult{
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

	digest := prepared.HitDigest
	if digest == "" {
		var err error
		digest, err = b.pushEnvironment(ctx, opts, progress, prepared, run, phaseDurations)
		if err != nil {
			return finish(err)
		}
	}
	image, err := registry.PinDigest(prepared.EnvRepo, digest)
	if err != nil {
		return finish(err)
	}
	resolvedOverlays, err := b.publishOverlays(ctx, opts, progress, prepared, run, phaseDurations)
	if err != nil {
		return finish(err)
	}
	result.ResolvedEnv = &envspec.ResolvedEnv{
		BuildKey:    prepared.BuildKey,
		ContentHash: prepared.ContentHash,
		Image:       image,
		Overlays:    resolvedOverlays,
	}
	result.CacheStats.RegistryHeadHit = !prepared.NeedsRun()

	return finish(nil)
}

// pushEnvironment appends the captured environment layer to the base image
// and pushes it to the buildKey tag.
func (b *Builder) pushEnvironment(
	ctx context.Context,
	opts Options,
	progress *report.Progress,
	prepared *PrepareResult,
	run *RunResult,
	phaseDurations map[report.Phase]int64,
) (string, error) {
	workdir := opts.Spec.Runtime.Workdir
	if workdir == "" {
		workdir = envspec.DefaultWorkdir
	}
	pushStart := time.Now()
	digest, err := b.pusher.AppendAndPush(ctx, registry.PushRequest{
		BaseRef:   prepared.BaseRef,
		TargetRef: prepared.EnvTagRef,
		Platform:  opts.Spec.Platform.ToOCI(),
		Layer: func() (io.ReadCloser, error) {
			return OpenOutputFile(opts.OutputDir, envLayerFile)
		},
		Env:        run.ImageEnv,
		User:       fmt.Sprintf("%d:%d", envspec.RuntimeUID, envspec.RuntimeGID),
		WorkingDir: workdir,
		Progress:   pushProgress(progress, report.PhaseBuildPush, prepared.EnvTagRef),
	})
	phaseDurations[report.PhaseBuildPush] = time.Since(pushStart).Milliseconds()
	if err != nil {
		return "", fmt.Errorf("push %s: %w", prepared.EnvTagRef, err)
	}

	return digest, nil
}

// pushProgress returns a registry.PushRequest progress callback that
// reports the bytes pushed to ref, at most once per pushProgressInterval
// and once when the push completes.
func pushProgress(progress *report.Progress, phase report.Phase, ref string) func(v1.Update) {
	var last time.Time

	return func(update v1.Update) {
		done := update.Total > 0 && update.Complete >= update.Total
		if update.Error != nil || (!done && time.Since(last) < pushProgressInterval) {
			return
		}
		last = time.Now()
		progress.Emit(report.ProgressEvent{
			Phase:   phase,
			Step:    ref,
			Status:  report.StepStatusRunning,
			Current: update.Complete,
			Total:   update.Total,
		})
	}
}

func fetchFeatures(
	ctx context.Context,
	reg RegistryClient,
	spec *envspec.EnvSpec,
	dir string,
	progress *report.Progress,
	phaseDurations map[report.Phase]int64,
) ([]feature.Prepared, error) {
	var raw []envspec.DevContainerFeature
	if spec.System != nil {
		for _, layer := range spec.System.Layers {
			if layer.Kind() == envspec.SystemLayerKindFeature {
				raw = append(raw, *layer.Feature)
			}
		}
	}
	if len(raw) == 0 {
		return nil, nil
	}

	start := time.Now()
	progress.Emit(report.ProgressEvent{
		Phase:   report.PhasePrefetchFeatures,
		Status:  report.StepStatusStarted,
		Message: fmt.Sprintf("fetching %d dev container feature(s)", len(raw)),
	})
	prepared, err := feature.Fetch(ctx, reg, raw, dir)
	phaseDurations[report.PhasePrefetchFeatures] = time.Since(start).Milliseconds()
	if err != nil {
		return nil, fmt.Errorf("fetch dev container features: %w", err)
	}

	return prepared, nil
}

func runSteps(
	ctx context.Context,
	opts Options,
	progress *report.Progress,
	steps []step.Step,
	run *RunResult,
) error {
	runStep := opts.RunStep
	if runStep == nil {
		runStep = RunShellStep
	}
	logs := opts.LogWriter
	if logs == nil {
		logs = io.Discard
	}

	for _, s := range steps {
		start := time.Now()
		progress.Emit(report.ProgressEvent{
			Phase:  report.PhaseBuildSteps,
			Step:   s.Name,
			Status: report.StepStatusStarted,
		})
		tail := &tailBuffer{
			limit: failedStepLogTailBytes,
		}
		// Step output reaches container logs and, for a failing step,
		// the WorkspaceSetupJob status; neither may show secret values.
		out := utils.NewRedactWriter(io.MultiWriter(logs, tail), opts.Secrets)
		err := runStep(ctx, s, stepEnv(opts.StepEnv, s.Env), out)
		if flushErr := out.Flush(); err == nil && flushErr != nil {
			err = flushErr
		}
		duration := time.Since(start)
		summary := report.BuildStepSummary{
			Name:       s.Name,
			Status:     report.StepStatusCompleted,
			DurationMs: duration.Milliseconds(),
		}
		if err != nil {
			summary.Status = report.StepStatusFailed
			summary.Error = err.Error()
			run.FailedStep = &report.FailedStep{
				Name:    s.Name,
				Error:   err.Error(),
				LogTail: tail.String(),
			}
		}
		run.Steps = append(run.Steps, summary)
		progress.Emit(report.ProgressEvent{
			Phase:    report.PhaseBuildSteps,
			Step:     s.Name,
			Status:   summary.Status,
			Duration: duration,
			Error:    summary.Error,
		})
		if err != nil {
			return fmt.Errorf("step %s: %w", s.Name, err)
		}
	}

	return nil
}

// sumDurations adds up the phase durations of all stages, which ran in
// different containers.
func sumDurations(phaseDurations map[report.Phase]int64) int64 {
	var total int64
	for k, v := range phaseDurations {
		if k != report.PhaseTotal {
			total += v
		}
	}

	return total
}

// skipUnder returns dir as a path to skip when it lies under root.
func skipUnder(root, dir string) []string {
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return nil
	}

	return []string{
		rel,
	}
}

// stepEnv returns base with the step's variables appended in name order.
// exec.Cmd uses the last value of a variable listed twice, so they
// replace variables of the same name in base.
func stepEnv(base []string, env map[string]string) []string {
	out := slices.Clone(base)
	for _, k := range slices.Sorted(maps.Keys(env)) {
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
	progress *report.Progress,
) (string, bool, error) {
	if noCache {
		return "", false, nil
	}
	start := time.Now()
	progress.Emit(report.ProgressEvent{
		Phase:   report.PhaseHeadCheck,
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
	progress.Emit(report.ProgressEvent{
		Phase:    report.PhaseHeadCheck,
		Step:     ref,
		Status:   report.StepStatusCached,
		Duration: time.Since(start),
		Message:  "registry HEAD cache hit",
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
