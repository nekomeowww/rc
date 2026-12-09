package builder

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"time"

	v1 "github.com/google/go-containerregistry/pkg/v1"
	ocispecs "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/samber/lo"

	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/registry"
	"github.com/nekomeowww/rc/enva/pkg/report"
)

// pushProgressInterval is the least time between two progress events of
// one push.
const pushProgressInterval = time.Second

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
	result := report.BuildResult{
		PhaseDurations: lo.Assign(prepared.PhaseDurations),
	}
	if run != nil {
		maps.Copy(result.PhaseDurations, run.PhaseDurations)
		result.Steps = run.Steps
		result.FailedStep = run.FailedStep
		result.CacheStats.TotalSteps = len(run.Steps)
	}

	resolved, err := b.publish(ctx, opts.withDefaults(), prepared, run, result.PhaseDurations)

	result.PhaseDurations[report.PhaseTotal] = sumDurations(result.PhaseDurations)

	if err != nil {
		result.Outcome = report.OutcomeFailed
		if ctx.Err() != nil || (run != nil && run.Cancelled) {
			result.Outcome = report.OutcomeCancelled
		}

		result.Error = err.Error()

		return &PublishResult{
			BuildResult: result,
		}, err
	}

	result.Outcome = report.OutcomeSucceeded
	result.ResolvedEnv = resolved
	result.CacheStats.RegistryHeadHit = !prepared.NeedsRun()

	return &PublishResult{
		ResolvedEnv: *resolved,
		BuildResult: result,
		CacheHit:    result.CacheStats.RegistryHeadHit,
	}, nil
}

// publish returns the resolved environment: it fails when an earlier
// stage failed, pushes the environment image on a registry miss and the
// built overlays, and records the push durations in phaseDurations.
func (b *Builder) publish(
	ctx context.Context,
	opts Options,
	prepared *PrepareResult,
	run *RunResult,
	phaseDurations map[report.Phase]int64,
) (*envspec.ResolvedEnv, error) {
	switch {
	case prepared.Error != "":
		return nil, errors.New(prepared.Error)
	case run != nil && run.Error != "":
		return nil, errors.New(run.Error)
	case run == nil && prepared.NeedsRun():
		return nil, errors.New("setup did not run")
	case prepared.NeedsRun() && b.pusher == nil:
		return nil, errors.New("in-place builder needs an image pusher")
	}

	progress := report.NewProgress(opts.ProgressWriter)

	digest := prepared.HitDigest
	if digest == "" {
		pushStart := time.Now()

		var err error

		digest, err = b.pusher.AppendAndPush(ctx, registry.PushRequest{
			BaseRef:   prepared.BaseRef,
			TargetRef: prepared.EnvTagRef,
			Platform:  imagePlatform(opts.Spec),
			Layer: func() (io.ReadCloser, error) {
				return OpenOutputFile(opts.OutputDir, envLayerFile)
			},
			Env:        run.ImageEnv,
			User:       fmt.Sprintf("%d:%d", envspec.RuntimeUID, envspec.RuntimeGID),
			WorkingDir: cmp.Or(opts.Spec.Runtime.Workdir, envspec.DefaultWorkdir),
			Progress:   newPushProgress(progress, report.PhaseBuildPush, prepared.EnvTagRef),
		})
		phaseDurations[report.PhaseBuildPush] = time.Since(pushStart).Milliseconds()

		if err != nil {
			return nil, fmt.Errorf("push %s: %w", prepared.EnvTagRef, err)
		}
	}

	image, err := registry.PinDigest(prepared.EnvRepo, digest)
	if err != nil {
		return nil, err
	}

	overlaysStart := time.Now()

	resolvedOverlays, err := b.publishOverlays(ctx, opts, progress, prepared, run)

	if run != nil && len(run.Overlays) > 0 {
		phaseDurations[report.PhaseBuildOverlaysPush] = time.Since(overlaysStart).Milliseconds()
	}

	if err != nil {
		return nil, err
	}

	return &envspec.ResolvedEnv{
		BuildKey:    prepared.BuildKey,
		ContentHash: prepared.ContentHash,
		Image:       image,
		Overlays:    resolvedOverlays,
	}, nil
}

// newPushProgress returns a registry.PushRequest progress callback that
// reports the bytes pushed to ref, at most once per pushProgressInterval
// and once when the push completes.
func newPushProgress(progress *report.Progress, phase report.Phase, ref string) func(v1.Update) {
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

// sumDurations adds up the phase durations of all stages, which ran in
// different containers.
func sumDurations(phaseDurations map[report.Phase]int64) int64 {
	return lo.Reduce(lo.Entries(phaseDurations), func(total int64, entry lo.Entry[report.Phase, int64], _ int) int64 {
		if entry.Key == report.PhaseTotal {
			return total
		}

		return total + entry.Value
	}, 0)
}

// imagePlatform returns the platform of the images the build stages push
// for spec.
//
// NOTICE: an EnvSpec may omit platform.os to mean any OS, but an image needs
// one. The build stages only capture a Linux root filesystem, so an omitted
// OS pushes a linux image.
func imagePlatform(spec *envspec.EnvSpec) ocispecs.Platform {
	platform := spec.Platform.ToOCI()
	platform.OS = cmp.Or(platform.OS, envspec.OSLinux.String())

	return platform
}
