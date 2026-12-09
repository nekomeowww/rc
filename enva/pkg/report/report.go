package report

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"strings"

	"github.com/nekomeowww/rc/enva/pkg/envspec"
)

const (
	// MaxTerminationLogBytes is the Kubernetes /dev/termination-log size limit (4 KiB).
	// NOTICE: the kubelet truncates a longer message, which would cut the
	// JSON, so the result is trimmed here instead. Reference: the
	// Container.TerminationMessagePath doc in k8s.io/api v0.37.3 core/v1,
	// which also caps all containers of a Pod at 12 KiB together.
	MaxTerminationLogBytes = 4096
	// MaxBuildResultSteps is the maximum number of step summaries kept in BuildResult.
	MaxBuildResultSteps = 20
)

// Phase is a part of a build whose duration BuildResult records and whose
// progress events name it.
type Phase string

const (
	// PhaseHeadCheck looks the environment image and built overlays up in
	// the registry.
	PhaseHeadCheck Phase = "head_check"
	// PhasePrefetchFeatures fetches the Dev Container Features.
	PhasePrefetchFeatures Phase = "prefetch_features"
	// PhaseBuildSteps runs the steps of the system section.
	PhaseBuildSteps Phase = "build_steps"
	// PhaseBuildCapture captures what the steps changed as a layer.
	PhaseBuildCapture Phase = "build_capture"
	// PhaseBuildPush pushes the environment image.
	PhaseBuildPush Phase = "build_push"
	// PhaseBuildOverlays builds and captures the overlays.
	PhaseBuildOverlays Phase = "build_overlays"
	// PhaseBuildOverlaysPush pushes the built overlays.
	PhaseBuildOverlaysPush Phase = "build_overlays_push"
	// PhaseTotal is the sum of the other phases, which ran in different
	// containers.
	PhaseTotal Phase = "total"
)

// Outcome is how a build ended.
type Outcome string

const (
	// OutcomeSucceeded indicates the build completed successfully.
	OutcomeSucceeded Outcome = "Succeeded"
	// OutcomeFailed indicates the build failed.
	OutcomeFailed Outcome = "Failed"
	// OutcomeCancelled indicates the build was cancelled before completion.
	OutcomeCancelled Outcome = "Cancelled"
)

// StepStatus is the state of a build step or phase.
type StepStatus string

const (
	// StepStatusStarted indicates a build step has started.
	StepStatusStarted StepStatus = "started"
	// StepStatusRunning reports the progress of a step that is still
	// running, such as the bytes of a push.
	StepStatusRunning StepStatus = "running"
	// StepStatusCached indicates a build step was satisfied from cache.
	StepStatusCached StepStatus = "cached"
	// StepStatusCompleted indicates a build step completed without error.
	StepStatusCompleted StepStatus = "completed"
	// StepStatusFailed indicates a build step failed.
	StepStatusFailed StepStatus = "failed"
	// StepStatusSkipped indicates a step did not run because it is gated
	// to another OS or cannot run where the build runs.
	StepStatusSkipped StepStatus = "skipped"
)

// BuildResult is the structured summary written to /dev/termination-log and decoded
// into WorkspaceSetupJob.Status.
type BuildResult struct {
	// Outcome is how the build ended. The controller reads it under the
	// JSON key "phase".
	Outcome        Outcome              `json:"phase"`
	ResolvedEnv    *envspec.ResolvedEnv `json:"resolvedEnv,omitempty"`
	Steps          []BuildStepSummary   `json:"steps,omitempty"`
	OmittedSteps   int                  `json:"omittedSteps,omitempty"`
	FailedStep     *FailedStep          `json:"failedStep,omitempty"`
	CacheStats     CacheStats           `json:"cacheStats,omitempty"`
	PhaseDurations map[Phase]int64      `json:"phaseDurations,omitempty"`
	Error          string               `json:"error,omitempty"`
}

// BuildStepSummary records observable status for a single build step.
type BuildStepSummary struct {
	Name       string     `json:"name"`
	Status     StepStatus `json:"status"`
	DurationMs int64      `json:"durationMs,omitempty"`
	Error      string     `json:"error,omitempty"`
}

// FailedStep records diagnostic context for the failing step.
type FailedStep struct {
	Name    string `json:"name"`
	Error   string `json:"error,omitempty"`
	LogTail string `json:"logTail,omitempty"`
}

// CacheStats summarizes cache hits observed during the build.
type CacheStats struct {
	RegistryHeadHit bool `json:"registryHeadHit,omitempty"`
	TotalSteps      int  `json:"totalSteps,omitempty"`
}

// EncodeTerminationLog marshals res into compact JSON guaranteed to fit within
// MaxTerminationLogBytes (4096 bytes) using priority-ordered trimming:
//  1. Cap Steps to MaxBuildResultSteps (20), counting dropped steps in OmittedSteps.
//  2. Progressively trim FailedStep.LogTail (keeping the tail).
//  3. Trim oldest non-failed Steps while incrementing OmittedSteps.
//  4. Drop PhaseDurations.
//  5. Drop remaining Steps (recording all in OmittedSteps).
//  6. Truncate Error and FailedStep.Error.
//  7. As a last resort, keep only the image and keys; a success whose
//     overlays do not fit becomes a failure instead of losing them.
func EncodeTerminationLog(res BuildResult) ([]byte, error) {
	return encodeTerminationLogWithLimit(res, MaxTerminationLogBytes)
}

// WriteTerminationLog encodes res to <= 4 KiB JSON and writes it to path.
// The kubelet bind-mounts the file, so it is written in place: renaming
// another file over it is not possible.
func WriteTerminationLog(path string, res BuildResult) error {
	data, err := EncodeTerminationLog(res)
	if err != nil {
		return err
	}

	err = os.WriteFile(path, data, 0o644)
	if err != nil {
		return fmt.Errorf("write termination log %q: %w", path, err)
	}

	return nil
}

func encodeTerminationLogWithLimit(res BuildResult, limit int) ([]byte, error) {
	out := cloneBuildResult(res)

	// Step 1: enforce MaxBuildResultSteps cap.
	if len(out.Steps) > MaxBuildResultSteps {
		dropped := len(out.Steps) - MaxBuildResultSteps
		out.Steps = out.Steps[dropped:]
		out.OmittedSteps += dropped
	}

	marshal := func() ([]byte, error) {
		data, err := json.Marshal(out)
		if err != nil {
			return nil, fmt.Errorf("marshal build result: %w", err)
		}

		return data, nil
	}

	const ellipsis = "..."

	data, err := fitTerminationLog(
		limit,
		marshal,
		// Step 2: progressively trim FailedStep.LogTail (keep tail).
		func(excess int) bool {
			if out.FailedStep == nil {
				return false
			}

			return trimLogTail(&out.FailedStep.LogTail, excess)
		},
		// Step 3: trim oldest Steps one by one, recording OmittedSteps.
		func(int) bool {
			return trimOldestStep(&out.Steps, &out.OmittedSteps, 0)
		},
		// Step 4: drop PhaseDurations.
		func(int) bool {
			if len(out.PhaseDurations) == 0 {
				return false
			}

			out.PhaseDurations = nil

			return true
		},
		// Step 5: truncate FailedStep.Error and top-level Error.
		func(int) bool {
			if out.FailedStep != nil && len(out.FailedStep.Error) > 256 {
				out.FailedStep.Error = truncateTail(out.FailedStep.Error, 256, ellipsis)
				return true
			}

			if len(out.Error) > 256 {
				out.Error = truncateHead(out.Error, 256)
				return true
			}

			return false
		},
		// Step 6: if still over limit (e.g., huge ResolvedEnv.Runtime or many overlays),
		// strip non-essential runtime details before dropping overlays.
		func(int) bool {
			if out.ResolvedEnv == nil {
				return false
			}

			before := out.ResolvedEnv.Runtime
			out.ResolvedEnv.Runtime = envspec.RuntimeSpec{}

			return len(before.Env) > 0 || len(before.PathPrepend) > 0 || before.Workdir != "" || before.ShellHook != ""
		},
	)
	if err != nil {
		return nil, err
	}

	if len(data) <= limit {
		return data, nil
	}

	// Step 7: hard fallback keeping phase + error + buildKey/image.
	minimal := minimalBuildResult(out, limit)

	data, err = json.Marshal(minimal)
	if err != nil {
		return nil, fmt.Errorf("marshal: %w", err)
	}

	return data, nil
}

// fitTerminationLog marshals with marshal and runs each trimmer in order
// until the JSON fits within limit bytes. A trimmer shrinks the payload
// and reports whether it made progress; it is called repeatedly while it
// returns true and the payload is still over limit.
func fitTerminationLog(limit int, marshal func() ([]byte, error), trimmers ...func(excess int) bool) ([]byte, error) {
	data, err := marshal()
	if err != nil {
		return nil, err
	}

	for _, trim := range trimmers {
		for len(data) > limit && trim(len(data)-limit) {
			data, err = marshal()
			if err != nil {
				return nil, err
			}
		}

		if len(data) <= limit {
			return data, nil
		}
	}

	return data, nil
}

func trimLogTail(tail *string, excess int) bool {
	if len(*tail) == 0 {
		return false
	}

	const prefix = "...(truncated)\n"

	raw := strings.TrimPrefix(*tail, prefix)
	// Trim at least excess + prefix len, or halve remaining tail.
	drop := max(excess+len(prefix), len(raw)/2)
	if drop >= len(raw) {
		*tail = ""
		return true
	}

	*tail = prefix + raw[drop:]

	return true
}

func trimOldestStep(steps *[]BuildStepSummary, omitted *int, minKeep int) bool {
	if len(*steps) <= minKeep {
		return false
	}

	*steps = (*steps)[1:]

	if omitted != nil {
		*omitted++
	}

	return true
}

// minimalBuildResult keeps only the phase, error, keys, and image of out. A
// success whose overlays it would drop becomes a failure: overlays reach
// the WorkspaceSetupJob only through the termination log, and a success
// without them would publish nothing and look complete.
func minimalBuildResult(out BuildResult, limit int) BuildResult {
	minimal := BuildResult{
		Outcome:      out.Outcome,
		OmittedSteps: out.OmittedSteps,
		CacheStats:   out.CacheStats,
		Error:        truncateHead(out.Error, 200),
	}
	if out.ResolvedEnv != nil {
		minimal.ResolvedEnv = &envspec.ResolvedEnv{
			BuildKey:    out.ResolvedEnv.BuildKey,
			ContentHash: out.ResolvedEnv.ContentHash,
			Image:       out.ResolvedEnv.Image,
		}
		if n := len(out.ResolvedEnv.Overlays); n > 0 && minimal.Outcome == OutcomeSucceeded {
			minimal.Outcome = OutcomeFailed
			minimal.Error = fmt.Sprintf(
				"the build result with %d overlays does not fit the %d-byte termination log; use fewer overlays",
				n,
				limit,
			)
		}
	}

	if out.FailedStep != nil {
		minimal.FailedStep = &FailedStep{
			Name:  truncateHead(out.FailedStep.Name, 128),
			Error: truncateHead(out.FailedStep.Error, 200),
		}
	}

	return minimal
}

func cloneBuildResult(res BuildResult) BuildResult {
	out := res
	if len(res.Steps) > 0 {
		out.Steps = make([]BuildStepSummary, len(res.Steps))
		copy(out.Steps, res.Steps)
	}

	if res.FailedStep != nil {
		fsCopy := *res.FailedStep
		out.FailedStep = &fsCopy
	}

	if len(res.PhaseDurations) > 0 {
		out.PhaseDurations = make(map[Phase]int64, len(res.PhaseDurations))
		maps.Copy(out.PhaseDurations, res.PhaseDurations)
	}

	if res.ResolvedEnv != nil {
		envCopy := *res.ResolvedEnv
		if len(res.ResolvedEnv.Overlays) > 0 {
			envCopy.Overlays = make([]envspec.ResolvedOverlay, len(res.ResolvedEnv.Overlays))
			copy(envCopy.Overlays, res.ResolvedEnv.Overlays)
		}

		out.ResolvedEnv = &envCopy
	}

	return out
}

func truncateHead(s string, maxLen int) string {
	const suffix = "..."

	if len(s) <= maxLen {
		return s
	}

	if maxLen <= len(suffix) {
		return s[:maxLen]
	}

	return strings.TrimSpace(s[:maxLen-len(suffix)]) + suffix
}

func truncateTail(s string, maxLen int, prefix string) string {
	if len(s) <= maxLen {
		return s
	}

	if maxLen <= len(prefix) {
		return s[len(s)-maxLen:]
	}

	return prefix + s[len(s)-(maxLen-len(prefix)):]
}
