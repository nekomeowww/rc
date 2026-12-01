package envbuilder

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	bkclient "github.com/moby/buildkit/client"
	"github.com/moby/buildkit/client/llb"
	"github.com/moby/buildkit/exporter/containerimage/exptypes"
	gwclient "github.com/moby/buildkit/frontend/gateway/client"
	"github.com/moby/buildkit/session"
	"github.com/moby/buildkit/session/secrets/secretsprovider"
	ocispecs "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/tonistiigi/fsutil"

	"github.com/nekomeowww/rc/pkg/envspec"
)

const (
	attrTrue       = "true"
	phaseHeadCheck = "head_check"
)

// SolveRequest captures everything needed to execute a compiled BuildKit LLB
// graph and export the resulting OCI image.
type SolveRequest struct {
	Compiled       *CompileResult
	TargetRef      string
	CacheRef       string
	Push           bool
	NoCache        bool
	CacheExport    bool
	CacheImport    bool
	Secrets        map[string][]byte
	Session        []session.Attachable
	ProgressWriter io.Writer
	OnProgress     func(ProgressEvent)
	Phase          string
}

// SolveOutcome summarizes the result of a single BuildKit solve execution.
type SolveOutcome struct {
	Digest     string
	Steps      []BuildStepSummary
	FailedStep *FailedStepDetail
	CacheStats BuildCacheStats
}

// Solver abstracts BuildKit solve execution so Builder can be tested without a
// live buildkitd daemon while production code uses BuildKitSolver.
type Solver interface {
	Solve(ctx context.Context, req SolveRequest) (*SolveOutcome, error)
}

// BuildKitSolver executes SolveRequests against a real *bkclient.Client.
type BuildKitSolver struct {
	client *bkclient.Client
}

// NewBuildKitSolver wraps a connected BuildKit client.
func NewBuildKitSolver(c *bkclient.Client) *BuildKitSolver {
	return &BuildKitSolver{client: c}
}

// Solve marshals the LLB state, attaches local mounts, build secrets (via
// secretsprovider.FromMap only), zstd image export, and registry max-mode
// cache export/import, then streams progress events while solving.
func (s *BuildKitSolver) Solve(ctx context.Context, req SolveRequest) (*SolveOutcome, error) {
	if s == nil || s.client == nil {
		return nil, errors.New("buildkit client is nil")
	}
	if req.Compiled == nil {
		return nil, errors.New("compiled LLB result is nil")
	}

	def, err := req.Compiled.State.Marshal(ctx, llb.Platform(req.Compiled.ImageConfig.Platform))
	if err != nil {
		return nil, fmt.Errorf("marshal LLB definition: %w", err)
	}

	cfgBytes, err := json.Marshal(req.Compiled.ImageConfig)
	if err != nil {
		return nil, fmt.Errorf("marshal OCI image config: %w", err)
	}

	solveOpt, err := buildSolveOpt(req)
	if err != nil {
		return nil, err
	}

	emitter := NewProgressEmitter(req.ProgressWriter, req.OnProgress)
	phase := req.Phase
	if phase == "" {
		phase = "build"
	}

	statusCh := make(chan *bkclient.SolveStatus, 64)
	tracker := newStepTracker(phase, emitter)

	var wg sync.WaitGroup
	wg.Go(func() {
		for st := range statusCh {
			if st != nil {
				tracker.ingest(st)
			}
		}
	})

	buildFn := func(bCtx context.Context, gw gwclient.Client) (*gwclient.Result, error) {
		res, solveErr := gw.Solve(bCtx, gwclient.SolveRequest{
			Definition: def.ToPB(),
		})
		if solveErr != nil {
			return nil, solveErr
		}
		res.AddMeta(exptypes.ExporterImageConfigKey, cfgBytes)
		return res, nil
	}

	resp, solveErr := s.client.Build(ctx, solveOpt, "rc-envbuilder", buildFn, statusCh)
	wg.Wait()

	outcome := tracker.outcome()
	if solveErr != nil {
		return outcome, solveErr
	}

	if resp != nil {
		outcome.Digest = resp.ExporterResponse[exptypes.ExporterImageDigestKey]
	}
	return outcome, nil
}

// buildSolveOpt constructs a bkclient.SolveOpt with zstd compression,
// registry cache export (mode=max) / import, local mounts, and BuildKit
// secret mounts (never passing secrets as build-args or image ENV).
func buildSolveOpt(req SolveRequest) (bkclient.SolveOpt, error) {
	exportAttrs := map[string]string{
		"name":              req.TargetRef,
		"compression":       "zstd",
		"force-compression": attrTrue,
		"oci-mediatypes":    attrTrue,
	}
	if req.Push {
		exportAttrs["push"] = attrTrue
	}

	opt := bkclient.SolveOpt{
		Exports: []bkclient.ExportEntry{
			{
				Type:  bkclient.ExporterImage,
				Attrs: exportAttrs,
			},
		},
		// NOTICE: Initialize FrontendAttrs to a non-nil map because
		// github.com/moby/buildkit@v0.35.1 client/solve.go calls
		// maps.Copy(frontendAttrs, cacheOpt.frontendAttrs) when CacheExports or
		// CacheImports are configured, which panics on a nil map.
		FrontendAttrs: map[string]string{},
		Session:       append([]session.Attachable(nil), req.Session...),
	}

	if len(req.Compiled.LocalDirs) > 0 {
		opt.LocalMounts = make(map[string]fsutil.FS, len(req.Compiled.LocalDirs))
		for name, dir := range req.Compiled.LocalDirs {
			localFS, err := fsutil.NewFS(dir)
			if err != nil {
				return bkclient.SolveOpt{}, fmt.Errorf("open local mount %q (%s): %w", name, dir, err)
			}
			opt.LocalMounts[name] = localFS
		}
	}

	if req.CacheRef != "" {
		if req.CacheExport {
			opt.CacheExports = []bkclient.CacheOptionsEntry{
				{
					Type: "registry",
					Attrs: map[string]string{
						"ref":  req.CacheRef,
						"mode": "max",
					},
				},
			}
		}
		if req.CacheImport && !req.NoCache {
			opt.CacheImports = []bkclient.CacheOptionsEntry{
				{
					Type: "registry",
					Attrs: map[string]string{
						"ref": req.CacheRef,
					},
				},
			}
		}
	}

	if len(req.Compiled.SecretIDs) > 0 {
		secretMap := make(map[string][]byte, len(req.Compiled.SecretIDs))
		for _, id := range req.Compiled.SecretIDs {
			val, ok := req.Secrets[id]
			if !ok {
				return bkclient.SolveOpt{}, fmt.Errorf("missing required build secret %q", id)
			}
			secretMap[id] = val
		}
		opt.Session = append(opt.Session, secretsprovider.FromMap(secretMap))
	}

	return opt, nil
}

// BuildOptions configures a full EnvSpec build via Builder.Build.
type BuildOptions struct {
	Spec              *envspec.EnvSpec
	Target            envspec.CompileTarget
	RegistryPrefix    string
	RepoName          string
	BasePresets       map[string]string
	BuilderVersion    string
	NoCache           bool
	Push              bool
	CacheExport       bool
	CacheImport       bool
	Secrets           map[string][]byte
	Session           []session.Attachable
	LocalContextDir   string
	FeatureCacheDir   string
	PixiBuilderImage  string
	ProtoBuilderImage string
	ProgressWriter    io.Writer
	OnProgress        func(ProgressEvent)
	// CacheScope keeps artifacts and caches of one scope (for example a
	// tenant) from being reused by another: it salts the buildKey, tags the
	// registry cache, and suffixes persistent cache mounts. Empty shares them.
	CacheScope string
}

// BuildOutcome is returned by Builder.Build and contains both the immutable
// ResolvedEnv and the structured BuildResult ready for /dev/termination-log.
type BuildOutcome struct {
	ResolvedEnv envspec.ResolvedEnv
	BuildResult BuildResult
	CacheHit    bool
}

// Builder compiles EnvSpecs into immutable OCI image@sha256 artifacts and
// WorkspaceSetup overlays using a RegistryClient and BuildKit Solver.
type Builder struct {
	registry RegistryClient
	solver   Solver
}

// NewBuilder constructs a Builder backed by reg and solver.
func NewBuilder(reg RegistryClient, solver Solver) *Builder {
	return &Builder{
		registry: reg,
		solver:   solver,
	}
}

// Build compiles and builds opts.Spec into immutable OCI image(s):
//  1. Resolves base digest and computes buildKey & contentHash.
//  2. Runs pre-build registry HEAD check on bk-<buildKey> (and overlay tags
//     when Flatten=false) to short-circuit cache hits in ~0s.
//  3. Pre-fetches, validates (CheckAllowed), and topologically sorts Dev
//     Container Features.
//  4. Compiles & builds overlays (either as separate setups/<name>:bk-<overlayKey>
//     images when Flatten=false, or folded via COPY --from when Flatten=true).
//  5. Compiles & solves the baked image with zstd compression and registry
//     mode=max cache export/import.
func (b *Builder) Build(ctx context.Context, opts BuildOptions) (*BuildOutcome, error) {
	if b == nil || b.registry == nil {
		return nil, errors.New("builder registry client is nil")
	}
	if err := opts.Spec.Validate(); err != nil {
		return nil, fmt.Errorf("validate envspec: %w", err)
	}
	if strings.TrimSpace(opts.RegistryPrefix) == "" {
		return nil, errors.New("registryPrefix must not be empty")
	}

	startTotal := time.Now()
	phaseDurations := make(map[string]int64)
	emitter := NewProgressEmitter(opts.ProgressWriter, opts.OnProgress)

	builderVer := opts.BuilderVersion
	if builderVer == "" {
		builderVer = BuilderVersion
	}
	repoName := opts.RepoName
	if repoName == "" {
		repoName = "default"
	}
	regPrefix := strings.TrimRight(opts.RegistryPrefix, "/")

	baseRef, err := resolveBaseImageRef(opts.Spec.Base, opts.BasePresets)
	if err != nil {
		return nil, err
	}
	baseDigest, err := b.registry.ResolveDigest(ctx, baseRef)
	if err != nil {
		return nil, fmt.Errorf("resolve base image digest for %q: %w", baseRef, err)
	}

	buildKey, err := opts.Spec.BuildKey(baseDigest, builderVer)
	if err != nil {
		return nil, fmt.Errorf("compute buildKey: %w", err)
	}
	buildKey = scopedKey(buildKey, opts.CacheScope)
	contentHash, err := opts.Spec.ContentHash(buildKey)
	if err != nil {
		return nil, fmt.Errorf("compute contentHash: %w", err)
	}

	envRepo := regPrefix + "/envs/" + repoName
	envTagRef := envRepo + ":" + BuildKeyTagPrefix + buildKey
	envCacheRef := scopedCacheRef(regPrefix+"/cache/"+repoName, opts.CacheScope)

	// Phase 1: Pre-build registry HEAD check on bk-<buildKey>.
	headStart := time.Now()
	bakeHitDigest, bakeHeadHit, err := b.checkBakeHead(ctx, envTagRef, opts.NoCache, emitter)
	if err != nil {
		return nil, err
	}

	// Resolve or build overlays.
	overlayStart := time.Now()
	ovResult, err := b.prepareOverlays(ctx, opts, regPrefix, builderVer, bakeHeadHit, emitter)
	phaseDurations[phaseHeadCheck] = time.Since(headStart).Milliseconds()
	if err != nil {
		phaseDurations["build_overlays"] = time.Since(overlayStart).Milliseconds()
		phaseDurations["total"] = time.Since(startTotal).Milliseconds()
		return &BuildOutcome{
			BuildResult: BuildResult{
				Phase:          BuildPhaseFailed,
				Steps:          ovResult.steps,
				CacheStats:     ovResult.cacheStats,
				PhaseDurations: phaseDurations,
				Error:          err.Error(),
			},
		}, err
	}
	if len(opts.Spec.Overlays) > 0 && !ovResult.allHeadHit {
		phaseDurations["build_overlays"] = time.Since(overlayStart).Milliseconds()
	}

	allSteps := ovResult.steps
	cacheStats := ovResult.cacheStats

	// Short-circuit in ~0s when HEAD hit for bake (and all separate overlays).
	if bakeHeadHit {
		if ovResult.allHeadHit {
			cacheStats.RegistryHeadHit = true
		}
		phaseDurations["total"] = time.Since(startTotal).Milliseconds()
		resolved := envspec.ResolvedEnv{
			BuildKey:    buildKey,
			ContentHash: contentHash,
			Image:       canonicalDigestRef(envRepo, bakeHitDigest),
			Overlays:    ovResult.resolved,
			Flattened:   opts.Target.Flatten,
			Runtime:     opts.Spec.Runtime,
		}
		return &BuildOutcome{
			ResolvedEnv: resolved,
			BuildResult: BuildResult{
				Phase:          BuildPhaseSucceeded,
				ResolvedEnv:    &resolved,
				Steps:          allSteps,
				CacheStats:     cacheStats,
				PhaseDurations: phaseDurations,
			},
			CacheHit: ovResult.allHeadHit,
		}, nil
	}

	if b.solver == nil {
		return nil, errors.New("builder solver is nil (required on cache miss)")
	}

	// Phase 2: Pre-fetch Dev Container Features.
	preparedFeatures, cleanupFeatures, featureDurMs, err := b.prefetchSpecFeatures(ctx, opts, emitter)
	if cleanupFeatures != nil {
		defer cleanupFeatures()
	}
	if err != nil {
		return nil, err
	}
	if featureDurMs >= 0 {
		phaseDurations["prefetch_features"] = featureDurMs
	}

	// Phase 3: Compile & solve Bake LLB.
	bakeStart := time.Now()
	compiledBake, err := CompileBakeLLB(opts.Spec, opts.Target, CompileBakeOptions{
		BasePresets:       opts.BasePresets,
		PreparedFeatures:  preparedFeatures,
		FlattenedOverlays: ovResult.flattened,
		NoCache:           opts.NoCache,
		CacheScope:        opts.CacheScope,
	})
	if err != nil {
		return nil, fmt.Errorf("compile bake LLB: %w", err)
	}

	solveOutcome, solveErr := b.solver.Solve(ctx, SolveRequest{
		Compiled:       compiledBake,
		TargetRef:      envTagRef,
		CacheRef:       envCacheRef,
		Push:           opts.Push,
		NoCache:        opts.NoCache,
		CacheExport:    opts.CacheExport,
		CacheImport:    opts.CacheImport,
		Secrets:        opts.Secrets,
		Session:        opts.Session,
		ProgressWriter: opts.ProgressWriter,
		OnProgress:     opts.OnProgress,
		Phase:          "build_bake",
	})
	phaseDurations["build_bake"] = time.Since(bakeStart).Milliseconds()
	phaseDurations["total"] = time.Since(startTotal).Milliseconds()

	if solveOutcome != nil {
		allSteps = append(allSteps, solveOutcome.Steps...)
		cacheStats.CachedSteps += solveOutcome.CacheStats.CachedSteps
		cacheStats.TotalSteps += solveOutcome.CacheStats.TotalSteps
	}

	if solveErr != nil {
		phase := BuildPhaseFailed
		if errors.Is(ctx.Err(), context.Canceled) {
			phase = BuildPhaseCancelled
		}
		var failedStep *FailedStepDetail
		if solveOutcome != nil {
			failedStep = solveOutcome.FailedStep
		}
		return &BuildOutcome{
			BuildResult: BuildResult{
				Phase:          phase,
				Steps:          allSteps,
				FailedStep:     failedStep,
				CacheStats:     cacheStats,
				PhaseDurations: phaseDurations,
				Error:          solveErr.Error(),
			},
		}, solveErr
	}

	finalImage := envTagRef
	if solveOutcome != nil && solveOutcome.Digest != "" {
		finalImage = canonicalDigestRef(envRepo, solveOutcome.Digest)
	}

	resolved := envspec.ResolvedEnv{
		BuildKey:    buildKey,
		ContentHash: contentHash,
		Image:       finalImage,
		Overlays:    ovResult.resolved,
		Flattened:   opts.Target.Flatten,
		Runtime:     opts.Spec.Runtime,
	}

	return &BuildOutcome{
		ResolvedEnv: resolved,
		BuildResult: BuildResult{
			Phase:          BuildPhaseSucceeded,
			ResolvedEnv:    &resolved,
			Steps:          allSteps,
			CacheStats:     cacheStats,
			PhaseDurations: phaseDurations,
		},
		CacheHit: false,
	}, nil
}

type preparedOverlaysResult struct {
	resolved   []envspec.ResolvedOverlay
	flattened  []FlattenedOverlayInput
	steps      []BuildStepSummary
	cacheStats BuildCacheStats
	allHeadHit bool
}

func (b *Builder) checkBakeHead(
	ctx context.Context,
	envTagRef string,
	noCache bool,
	emitter *ProgressEmitter,
) (string, bool, error) {
	if noCache {
		return "", false, nil
	}
	start := time.Now()
	emitter.Emit(ProgressEvent{
		Phase:   phaseHeadCheck,
		Step:    envTagRef,
		Status:  StepStatusStarted,
		Message: "checking registry for pre-built artifact",
	})
	digest, found, err := b.registry.Head(ctx, envTagRef)
	if err != nil {
		return "", false, fmt.Errorf("pre-build HEAD check %q: %w", envTagRef, err)
	}
	if found && digest != "" {
		emitter.Emit(ProgressEvent{
			Phase:      phaseHeadCheck,
			Step:       envTagRef,
			Status:     StepStatusCached,
			Cached:     true,
			DurationMs: time.Since(start).Milliseconds(),
			Message:    "registry HEAD cache hit",
		})
		return digest, true, nil
	}
	return "", false, nil
}

func (b *Builder) prepareOverlays(
	ctx context.Context,
	opts BuildOptions,
	regPrefix string,
	builderVer string,
	bakeHeadHit bool,
	emitter *ProgressEmitter,
) (preparedOverlaysResult, error) {
	res := preparedOverlaysResult{allHeadHit: true}
	if len(opts.Spec.Overlays) == 0 {
		return res, nil
	}

	if opts.Target.Flatten {
		if bakeHeadHit {
			return res, nil
		}
		res.allHeadHit = false
		for _, ov := range opts.Spec.Overlays {
			compiledOv, err := CompileOverlayLLB(
				ov,
				opts.Spec.Platform,
				opts.Target,
				CompileOverlayOptions{
					LocalContextDir:   opts.LocalContextDir,
					PixiBuilderImage:  opts.PixiBuilderImage,
					ProtoBuilderImage: opts.ProtoBuilderImage,
					NoCache:           opts.NoCache,
					CacheScope:        opts.CacheScope,
				},
			)
			if err != nil {
				return res, err
			}
			res.flattened = append(res.flattened, FlattenedOverlayInput{
				Overlay:    ov,
				State:      compiledOv.State,
				MountPath:  compiledOv.MountPath,
				Activation: compiledOv.Activation,
				LocalDirs:  compiledOv.LocalDirs,
			})
		}
		return res, nil
	}

	for _, ov := range opts.Spec.Overlays {
		resOv, ovHit, ovSteps, ovStats, err := b.resolveOrBuildOverlay(
			ctx,
			ov,
			opts,
			regPrefix,
			builderVer,
			emitter,
		)
		if err != nil {
			return res, err
		}
		if !ovHit {
			res.allHeadHit = false
		}
		res.steps = append(res.steps, ovSteps...)
		res.cacheStats.CachedSteps += ovStats.CachedSteps
		res.cacheStats.TotalSteps += ovStats.TotalSteps
		res.resolved = append(res.resolved, resOv)
	}
	return res, nil
}

func (b *Builder) prefetchSpecFeatures(
	ctx context.Context,
	opts BuildOptions,
	emitter *ProgressEmitter,
) ([]PreparedFeature, func(), int64, error) {
	var rawFeatures []envspec.DevContainerFeature
	if opts.Spec.Bake != nil {
		for _, layer := range opts.Spec.Bake.Layers {
			if layer.Feature != nil {
				rawFeatures = append(rawFeatures, *layer.Feature)
			}
		}
	}
	if len(rawFeatures) == 0 {
		return nil, nil, -1, nil
	}

	featureCacheDir := opts.FeatureCacheDir
	var cleanup func()
	if featureCacheDir == "" {
		tmpDir, err := os.MkdirTemp("", "rc-envbuilder-features-*")
		if err != nil {
			return nil, nil, -1, fmt.Errorf("create temp feature cache dir: %w", err)
		}
		featureCacheDir = tmpDir
		cleanup = func() { _ = os.RemoveAll(tmpDir) }
	}

	start := time.Now()
	emitter.Emit(ProgressEvent{
		Phase:   "prefetch_features",
		Status:  StepStatusStarted,
		Message: fmt.Sprintf("pre-fetching %d dev container feature(s)", len(rawFeatures)),
	})
	prepared, err := PrefetchFeatures(ctx, b.registry, rawFeatures, featureCacheDir)
	if err != nil {
		if cleanup != nil {
			cleanup()
		}
		return nil, nil, -1, fmt.Errorf("prefetch dev container features: %w", err)
	}
	durMs := time.Since(start).Milliseconds()
	emitter.Emit(ProgressEvent{
		Phase:      "prefetch_features",
		Status:     StepStatusCompleted,
		DurationMs: durMs,
	})
	return prepared, cleanup, durMs, nil
}

func (b *Builder) resolveOrBuildOverlay(
	ctx context.Context,
	ov envspec.OverlayRef,
	opts BuildOptions,
	regPrefix string,
	builderVer string,
	emitter *ProgressEmitter,
) (envspec.ResolvedOverlay, bool, []BuildStepSummary, BuildCacheStats, error) {
	mountPath := CanonicalOverlayMountPath(ov)

	// Pre-built OCI / weights overlays only need digest resolution.
	if ov.Kind == envspec.OverlayKindOCI || ov.Kind == envspec.OverlayKindWeights {
		digest, err := b.registry.ResolveDigest(ctx, ov.Ref)
		if err != nil {
			return envspec.ResolvedOverlay{}, false, nil, BuildCacheStats{}, fmt.Errorf(
				"resolve overlay %q digest: %w",
				ov.Name,
				err,
			)
		}
		return envspec.ResolvedOverlay{
			Name:      ov.Name,
			Image:     canonicalDigestRef(stripTagAndDigest(ov.Ref), digest),
			MountPath: mountPath,
			Default:   ov.Default,
		}, true, nil, BuildCacheStats{}, nil
	}

	lockHash, err := hashOverlayLockfile(opts.LocalContextDir, ov.LockPath)
	if err != nil {
		return envspec.ResolvedOverlay{}, false, nil, BuildCacheStats{}, err
	}

	ovKey, err := OverlayKey(opts.Spec.Platform, ov, lockHash, builderVer)
	if err != nil {
		return envspec.ResolvedOverlay{}, false, nil, BuildCacheStats{}, err
	}

	setupRepo := regPrefix + "/setups/" + ov.Name
	ovKey = scopedKey(ovKey, opts.CacheScope)
	setupTagRef := setupRepo + ":" + BuildKeyTagPrefix + ovKey
	setupCacheRef := scopedCacheRef(regPrefix+"/cache/setup-"+ov.Name, opts.CacheScope)

	compiledOv, err := CompileOverlayLLB(
		ov,
		opts.Spec.Platform,
		opts.Target,
		CompileOverlayOptions{
			LocalContextDir:   opts.LocalContextDir,
			PixiBuilderImage:  opts.PixiBuilderImage,
			ProtoBuilderImage: opts.ProtoBuilderImage,
			NoCache:           opts.NoCache,
			CacheScope:        opts.CacheScope,
		},
	)
	if err != nil {
		return envspec.ResolvedOverlay{}, false, nil, BuildCacheStats{}, err
	}

	// Pre-build HEAD check on setups/<name>:bk-<overlayKey>.
	if !opts.NoCache {
		digest, found, headErr := b.registry.Head(ctx, setupTagRef)
		if headErr != nil {
			return envspec.ResolvedOverlay{}, false, nil, BuildCacheStats{}, fmt.Errorf(
				"overlay HEAD check %q: %w",
				setupTagRef,
				headErr,
			)
		}
		if found && digest != "" {
			emitter.Emit(ProgressEvent{
				Phase:   phaseHeadCheck,
				Step:    setupTagRef,
				Status:  StepStatusCached,
				Cached:  true,
				Message: "overlay registry HEAD hit",
			})
			return envspec.ResolvedOverlay{
				Name:       ov.Name,
				Image:      canonicalDigestRef(setupRepo, digest),
				MountPath:  mountPath,
				Default:    ov.Default,
				Activation: compiledOv.Activation,
			}, true, nil, BuildCacheStats{RegistryHeadHit: true}, nil
		}
	}

	if b.solver == nil {
		return envspec.ResolvedOverlay{}, false, nil, BuildCacheStats{}, errors.New(
			"builder solver is nil (required to build overlay on cache miss)",
		)
	}

	solveOut, solveErr := b.solver.Solve(ctx, SolveRequest{
		Compiled:       compiledOv,
		TargetRef:      setupTagRef,
		CacheRef:       setupCacheRef,
		Push:           opts.Push,
		NoCache:        opts.NoCache,
		CacheExport:    opts.CacheExport,
		CacheImport:    opts.CacheImport,
		Session:        opts.Session,
		ProgressWriter: opts.ProgressWriter,
		OnProgress:     opts.OnProgress,
		Phase:          "build_overlay_" + ov.Name,
	})
	if solveErr != nil {
		return envspec.ResolvedOverlay{}, false, nil, BuildCacheStats{}, fmt.Errorf(
			"build overlay %q: %w",
			ov.Name,
			solveErr,
		)
	}

	ovImage := setupTagRef
	if solveOut != nil && solveOut.Digest != "" {
		ovImage = canonicalDigestRef(setupRepo, solveOut.Digest)
	}

	var steps []BuildStepSummary
	var stats BuildCacheStats
	if solveOut != nil {
		steps = solveOut.Steps
		stats = solveOut.CacheStats
	}

	return envspec.ResolvedOverlay{
		Name:       ov.Name,
		Image:      ovImage,
		MountPath:  mountPath,
		Default:    ov.Default,
		Activation: compiledOv.Activation,
	}, false, steps, stats, nil
}

func hashOverlayLockfile(contextDir, lockPath string) (string, error) {
	if strings.TrimSpace(contextDir) == "" || strings.TrimSpace(lockPath) == "" {
		return "", nil
	}
	fullPath := filepath.Join(contextDir, lockPath)
	raw, err := os.ReadFile(fullPath)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read overlay lockfile %q: %w", fullPath, err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// stepTracker aggregates BuildKit SolveStatus vertex events into normalized
// NDJSON ProgressEvents and a bounded BuildStepSummary list.
type stepTracker struct {
	phase   string
	emitter *ProgressEmitter

	order    []string
	vertices map[string]*vertexState
}

type vertexState struct {
	name      string
	started   *time.Time
	completed *time.Time
	cached    bool
	errMsg    string
	logs      strings.Builder
	emitted   string
}

func newStepTracker(phase string, emitter *ProgressEmitter) *stepTracker {
	return &stepTracker{
		phase:    phase,
		emitter:  emitter,
		vertices: make(map[string]*vertexState),
	}
}

func (t *stepTracker) ingest(st *bkclient.SolveStatus) {
	for _, v := range st.Vertexes {
		key := v.Digest.String()
		vs, ok := t.vertices[key]
		if !ok {
			vs = &vertexState{name: v.Name}
			t.vertices[key] = vs
			t.order = append(t.order, key)
		}
		if v.Name != "" {
			vs.name = v.Name
		}
		if v.Started != nil {
			vs.started = v.Started
		}
		if v.Completed != nil {
			vs.completed = v.Completed
		}
		if v.Cached {
			vs.cached = true
		}
		if v.Error != "" {
			vs.errMsg = v.Error
		}

		status := ""
		switch {
		case vs.errMsg != "":
			status = StepStatusFailed
		case vs.cached && vs.completed != nil:
			status = StepStatusCached
		case vs.completed != nil:
			status = StepStatusCompleted
		case vs.started != nil:
			status = StepStatusStarted
		}

		if status != "" && status != vs.emitted {
			vs.emitted = status
			var durMs int64
			if vs.started != nil && vs.completed != nil {
				durMs = vs.completed.Sub(*vs.started).Milliseconds()
			}
			t.emitter.Emit(ProgressEvent{
				Phase:      t.phase,
				Step:       vs.name,
				Status:     status,
				Cached:     vs.cached,
				DurationMs: durMs,
				Error:      vs.errMsg,
			})
		}
	}

	for _, l := range st.Logs {
		key := l.Vertex.String()
		if vs, ok := t.vertices[key]; ok && len(l.Data) > 0 {
			// Cap per-vertex in-memory log buffer to 16 KiB to avoid unbounded RAM.
			const maxBuf = 16 * 1024
			if vs.logs.Len() < maxBuf {
				remaining := maxBuf - vs.logs.Len()
				data := l.Data
				if len(data) > remaining {
					data = data[len(data)-remaining:]
				}
				vs.logs.Write(data)
			}
		}
	}
}

func (t *stepTracker) outcome() *SolveOutcome {
	out := &SolveOutcome{
		Steps: make([]BuildStepSummary, 0, len(t.order)),
	}
	for _, key := range t.order {
		vs := t.vertices[key]
		status := vs.emitted
		if status == "" {
			status = StepStatusStarted
		}
		var durMs int64
		if vs.started != nil && vs.completed != nil {
			durMs = vs.completed.Sub(*vs.started).Milliseconds()
		}
		out.Steps = append(out.Steps, BuildStepSummary{
			Name:       vs.name,
			Status:     status,
			Cached:     vs.cached,
			DurationMs: durMs,
			Error:      vs.errMsg,
		})
		out.CacheStats.TotalSteps++
		if vs.cached {
			out.CacheStats.CachedSteps++
		}
		if vs.errMsg != "" && out.FailedStep == nil {
			out.FailedStep = &FailedStepDetail{
				Name:    vs.name,
				Error:   vs.errMsg,
				LogTail: vs.logs.String(),
			}
		}
	}
	return out
}

// Compile-time interface check.
var _ ocispecs.Image = ocispecs.Image{}
