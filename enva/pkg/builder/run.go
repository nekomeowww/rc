package builder

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/nekomeowww/rc/enva/pkg/builder/step"
	"github.com/nekomeowww/rc/enva/pkg/feature"
	"github.com/nekomeowww/rc/enva/pkg/fslayer"
	"github.com/nekomeowww/rc/enva/pkg/report"
	"github.com/nekomeowww/rc/enva/pkg/utils"
)

// failedStepLogTailBytes bounds the output of a failing step kept for
// status.
// NOTICE: half of report.MaxTerminationLogBytes, the 4 KiB termination
// log that carries the tail to the WorkspaceSetupJob status, so the rest
// of the BuildResult still fits; report.EncodeTerminationLog trims it
// further when it does not. The full output stays in the container log.
const failedStepLogTailBytes = 2048

// Run runs the steps of opts.Spec in place and captures what they changed
// under opts.Root into layers in opts.OutputDir. It needs no registry
// access. Failures are recorded in the returned RunResult as well as
// returned.
func (b *Builder) Run(ctx context.Context, opts Options, prepared *PrepareResult) (*RunResult, error) {
	run := &RunResult{
		PhaseDurations: make(map[report.Phase]int64),
	}

	err := b.run(ctx, opts.withDefaults(), prepared, run)
	if err != nil {
		run.Error = err.Error()
		run.Cancelled = ctx.Err() != nil

		return run, err
	}

	return run, nil
}

// run fills in run: on a registry miss the environment layer, then every
// overlay left to build.
func (b *Builder) run(ctx context.Context, opts Options, prepared *PrepareResult, run *RunResult) error {
	progress := report.NewProgress(opts.ProgressWriter)

	err := os.MkdirAll(opts.OutputDir, 0o755)
	if err != nil {
		return fmt.Errorf("create output dir: %w", err)
	}
	// The run stage reads the prepared dir read-only, and Dev Container
	// Feature install scripts may write into their own directory.
	features, err := copyFeatures(prepared.Features, filepath.Join(opts.OutputDir, "features"))
	if err != nil {
		return err
	}

	if prepared.HitDigest == "" {
		err := buildEnvironmentLayer(ctx, opts, progress, features, prepared.Overlays, run)
		if err != nil {
			return err
		}
	}

	overlaysStart := time.Now()

	err = b.buildOverlays(ctx, opts, progress, prepared.Overlays, prepared.LockMode, run)
	if len(run.Overlays) > 0 || err != nil {
		run.PhaseDurations[report.PhaseBuildOverlays] = time.Since(overlaysStart).Milliseconds()
	}

	return err
}

// buildEnvironmentLayer runs the steps of the system section in place and
// captures what they changed under opts.Root, except the overlays' mount
// paths, into the environment layer. It records the steps, the image
// environment, the layer stats, and the phase durations in run.
func buildEnvironmentLayer(
	ctx context.Context,
	opts Options,
	progress *report.Progress,
	features []feature.Prepared,
	overlays []PreparedOverlay,
	run *RunResult,
) error {
	plan, err := NewSystemPlan(opts.Spec, features, opts.Secrets)
	if err != nil {
		return err
	}

	run.ImageEnv = plan.ImageEnv

	skip := slices.Clone(opts.Skip)
	skip = append(skip, skipUnder(opts.Root, opts.PreparedDir)...)

	skip = append(skip, skipUnder(opts.Root, opts.OutputDir)...)
	for _, po := range overlays {
		skip = append(skip, po.MountPath)
	}

	snapOpts := fslayer.Options{
		Root: opts.Root,
		Skip: skip,
	}

	before, err := fslayer.Take(snapOpts)
	if err != nil {
		return err
	}

	stepsStart := time.Now()

	for _, s := range plan.Steps {
		var summary report.BuildStepSummary

		summary, run.FailedStep, err = runStep(ctx, opts, progress, s)
		run.Steps = append(run.Steps, summary)

		if err != nil {
			break
		}
	}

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

// runStep runs s with opts.RunStep in opts.StepEnv plus the step's own
// variables. Its output goes to opts.LogWriter with the secrets redacted,
// and the last failedStepLogTailBytes of it are kept for a failure. It
// returns the step's summary and, when it failed, the failed step.
func runStep(
	ctx context.Context,
	opts Options,
	progress *report.Progress,
	srv step.Step,
) (report.BuildStepSummary, *report.FailedStep, error) {
	start := time.Now()

	progress.Emit(report.ProgressEvent{
		Phase:  report.PhaseBuildSteps,
		Step:   srv.Name,
		Status: report.StepStatusStarted,
	})

	tail := &tailBuffer{
		limit: failedStepLogTailBytes,
	}
	// Step output reaches container logs and, for a failing step,
	// the WorkspaceSetupJob status; neither may show secret values.
	out := utils.NewRedactWriter(io.MultiWriter(opts.LogWriter, tail), opts.Secrets)
	// exec.Cmd uses the last value of a variable listed twice; MergeEnv
	// lists each once, with the step's value.
	err := opts.RunStep(ctx, srv, utils.MergeEnv(opts.StepEnv, srv.Env), out)

	flushErr := out.Flush()
	if err == nil && flushErr != nil {
		err = flushErr
	}

	duration := time.Since(start)
	summary := report.BuildStepSummary{
		Name:       srv.Name,
		Status:     report.StepStatusCompleted,
		DurationMs: duration.Milliseconds(),
	}

	var (
		failed      *report.FailedStep
		redactedErr string
	)
	if err != nil {
		redactedErr = redactText(err.Error(), opts.Secrets)
		summary.Status = report.StepStatusFailed
		summary.Error = redactedErr
		failed = &report.FailedStep{
			Name:    srv.Name,
			Error:   redactedErr,
			LogTail: tail.String(),
		}
	}

	progress.Emit(report.ProgressEvent{
		Phase:    report.PhaseBuildSteps,
		Step:     srv.Name,
		Status:   summary.Status,
		Duration: duration,
		Error:    summary.Error,
	})

	if err != nil {
		return summary, failed, fmt.Errorf("step %s: %s", srv.Name, redactedErr)
	}

	return summary, nil, nil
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

func redactText(text string, secrets map[string][]byte) string {
	if text == "" || len(secrets) == 0 {
		return text
	}

	var buf bytes.Buffer

	rw := utils.NewRedactWriter(&buf, secrets)
	_, _ = rw.Write([]byte(text))
	_ = rw.Flush()

	return buf.String()
}
