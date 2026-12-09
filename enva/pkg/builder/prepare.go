package builder

import (
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"time"

	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/feature"
	"github.com/nekomeowww/rc/enva/pkg/registry"
	"github.com/nekomeowww/rc/enva/pkg/report"
)

// Prepare resolves the base digest and buildKey, looks the artifact up in
// the registry, and on a miss fetches the Dev Container Features into
// opts.PreparedDir. Failures after the spec is valid are recorded in the
// returned PrepareResult as well as returned.
func (b *Builder) Prepare(ctx context.Context, opts Options) (*PrepareResult, error) {
	if b.registry == nil {
		return nil, errors.New("in-place builder needs a registry client")
	}

	if err := opts.Spec.Validate(); err != nil {
		return nil, fmt.Errorf("validate envspec: %w", err)
	}

	prepared := &PrepareResult{
		LockMode:       opts.LockMode,
		PhaseDurations: make(map[report.Phase]int64),
	}
	if err := b.prepare(ctx, opts.withDefaults(), prepared); err != nil {
		prepared.Error = err.Error()
		return prepared, err
	}

	return prepared, nil
}

// prepare fills in prepared: the keys and references of the environment
// image, whether the registry holds it, the overlays, the overlay tools
// in opts.PreparedDir, and, on a miss, the fetched features.
func (b *Builder) prepare(ctx context.Context, opts Options, prepared *PrepareResult) error {
	if opts.RegistryPrefix == "" {
		return errors.New("registryPrefix must not be empty")
	}

	progress := report.NewProgress(opts.ProgressWriter)

	baseRef, err := opts.Spec.Base.ResolveImageRef(nil)
	if err != nil {
		return err
	}
	// NOTICE: the build Pod runs baseRef by tag, so a tag moved between the
	// image pull and this lookup would put the layer on another base. Base
	// tags rarely move within a build; pinning needs the Pod's image digest.
	baseDigest, err := b.registry.ResolveDigest(ctx, baseRef)
	if err != nil {
		return fmt.Errorf("resolve base image digest for %q: %w", baseRef, err)
	}

	buildKey, err := opts.Spec.ComputeBuildKey(baseDigest, Version)
	if err != nil {
		return fmt.Errorf("compute buildKey: %w", err)
	}

	prepared.BuildKey = envspec.ComputeScopedKey(buildKey, opts.CacheScope)

	prepared.ContentHash, err = opts.Spec.ComputeContentHash(prepared.BuildKey)
	if err != nil {
		return fmt.Errorf("compute contentHash: %w", err)
	}

	prepared.BaseRef, err = registry.PinDigest(baseRef, baseDigest)
	if err != nil {
		return err
	}

	prepared.EnvRepo = path.Join(opts.RegistryPrefix, "envs", opts.RepoName)
	prepared.EnvTagRef = prepared.EnvRepo + ":" + BuildKeyTagPrefix + prepared.BuildKey

	// The environment and the built overlays are looked up together, as
	// the head_check phase.
	headStart := time.Now()

	prepared.HitDigest, err = b.findEnvironment(ctx, prepared.EnvTagRef, opts.NoCache, progress)
	if err == nil {
		prepared.Overlays, err = b.resolveOverlays(ctx, opts)
	}

	prepared.PhaseDurations[report.PhaseHeadCheck] = time.Since(headStart).Milliseconds()

	if err != nil {
		return err
	}

	toolsDir := filepath.Join(opts.PreparedDir, "bin")
	if err := b.copyOverlayTools(prepared.Overlays, opts.ToolsDir, opts.CABundleFile, toolsDir); err != nil {
		return err
	}

	if prepared.HitDigest != "" {
		return nil
	}

	features := systemFeatures(opts.Spec)
	if len(features) == 0 {
		return nil
	}

	fetchStart := time.Now()

	progress.Emit(report.ProgressEvent{
		Phase:   report.PhasePrefetchFeatures,
		Status:  report.StepStatusStarted,
		Message: fmt.Sprintf("fetching %d dev container feature(s)", len(features)),
	})

	prepared.Features, err = feature.Fetch(ctx, b.registry, features, filepath.Join(opts.PreparedDir, "features"))
	prepared.PhaseDurations[report.PhasePrefetchFeatures] = time.Since(fetchStart).Milliseconds()

	if err != nil {
		return fmt.Errorf("fetch dev container features: %w", err)
	}

	return nil
}

// findEnvironment looks the environment image up at ref and returns its
// digest when the registry holds it, or "" on a miss or with noCache.
func (b *Builder) findEnvironment(
	ctx context.Context,
	ref string,
	noCache bool,
	progress *report.Progress,
) (string, error) {
	if noCache {
		return "", nil
	}

	start := time.Now()

	progress.Emit(report.ProgressEvent{
		Phase:   report.PhaseHeadCheck,
		Step:    ref,
		Status:  report.StepStatusStarted,
		Message: "checking registry for pre-built artifact",
	})

	digest, found, err := b.registry.Head(ctx, ref)
	if err != nil {
		return "", fmt.Errorf("pre-build HEAD check %q: %w", ref, err)
	}

	if !found || digest == "" {
		return "", nil
	}

	progress.Emit(report.ProgressEvent{
		Phase:    report.PhaseHeadCheck,
		Step:     ref,
		Status:   report.StepStatusCached,
		Duration: time.Since(start),
		Message:  "registry HEAD cache hit",
	})

	return digest, nil
}

// systemFeatures returns the Dev Container Features of the system section
// of spec, in the order its layers list them.
func systemFeatures(spec *envspec.EnvSpec) []envspec.DevContainerFeature {
	if spec.System == nil {
		return nil
	}

	var features []envspec.DevContainerFeature

	for _, layer := range spec.System.Layers {
		if layer.Kind() == envspec.SystemLayerKindFeature {
			features = append(features, *layer.Feature)
		}
	}

	return features
}
