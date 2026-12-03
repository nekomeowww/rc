package report

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/nekomeowww/rc/envbuild/pkg/envspec"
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

	// BuildPhaseSucceeded indicates the build completed successfully.
	BuildPhaseSucceeded = "Succeeded"
	// BuildPhaseFailed indicates the build failed.
	BuildPhaseFailed = "Failed"
	// BuildPhaseCancelled indicates the build was cancelled before completion.
	BuildPhaseCancelled = "Cancelled"

	// StepStatusStarted indicates a build step has started.
	StepStatusStarted = "started"
	// StepStatusCached indicates a build step was satisfied from cache.
	StepStatusCached = "cached"
	// StepStatusCompleted indicates a build step completed without error.
	StepStatusCompleted = "completed"
	// StepStatusFailed indicates a build step failed.
	StepStatusFailed = "failed"
)

// ProgressEvent is a single normalized NDJSON progress event emitted during a build.
type ProgressEvent struct {
	Timestamp  time.Time `json:"timestamp"`
	Phase      string    `json:"phase"`
	Step       string    `json:"step,omitempty"`
	Status     string    `json:"status"`
	Message    string    `json:"message,omitempty"`
	Cached     bool      `json:"cached,omitempty"`
	DurationMs int64     `json:"durationMs,omitempty"`
	Error      string    `json:"error,omitempty"`
}

// ProgressEmitter writes normalized NDJSON ProgressEvents to an optional io.Writer
// and forwards them to an optional callback.
type ProgressEmitter struct {
	mu       sync.Mutex
	writer   io.Writer
	callback func(ProgressEvent)
}

// NewProgressEmitter creates a ProgressEmitter writing NDJSON lines to w and/or calling cb.
func NewProgressEmitter(w io.Writer, cb func(ProgressEvent)) *ProgressEmitter {
	return &ProgressEmitter{
		writer:   w,
		callback: cb,
	}
}

// Emit serializes ev as a single NDJSON line and invokes any configured callback.
func (e *ProgressEmitter) Emit(ev ProgressEvent) {
	if e == nil {
		return
	}
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	if e.writer != nil {
		if data, err := json.Marshal(ev); err == nil {
			_, _ = e.writer.Write(append(data, '\n'))
		}
	}
	if e.callback != nil {
		e.callback(ev)
	}
}

// BuildResult is the structured summary written to /dev/termination-log and decoded
// into WorkspaceSetupJob.Status.
type BuildResult struct {
	Phase          string               `json:"phase"`
	ResolvedEnv    *envspec.ResolvedEnv `json:"resolvedEnv,omitempty"`
	Steps          []BuildStepSummary   `json:"steps,omitempty"`
	OmittedSteps   int                  `json:"omittedSteps,omitempty"`
	FailedStep     *FailedStepDetail    `json:"failedStep,omitempty"`
	CacheStats     BuildCacheStats      `json:"cacheStats,omitempty"`
	PhaseDurations map[string]int64     `json:"phaseDurations,omitempty"`
	Error          string               `json:"error,omitempty"`
}

// BuildStepSummary records observable status for a single build step.
type BuildStepSummary struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	DurationMs int64  `json:"durationMs,omitempty"`
	Error      string `json:"error,omitempty"`
}

// FailedStepDetail records diagnostic context for the failing step.
type FailedStepDetail struct {
	Name    string `json:"name"`
	Error   string `json:"error,omitempty"`
	LogTail string `json:"logTail,omitempty"`
}

// BuildCacheStats summarizes cache hits observed during the build.
type BuildCacheStats struct {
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

// WriteTerminationLog encodes res to <= 4 KiB JSON and writes it atomically to path.
func WriteTerminationLog(path string, res BuildResult) error {
	data, err := EncodeTerminationLog(res)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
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

	data, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("marshal build result: %w", err)
	}
	if len(data) <= limit {
		return data, nil
	}

	// Step 2: progressively trim FailedStep.LogTail (keep tail).
	if out.FailedStep != nil && len(out.FailedStep.LogTail) > 0 {
		data, err = trimFailedStepLogTail(&out, limit)
		if err != nil {
			return nil, err
		}
		if len(data) <= limit {
			return data, nil
		}
	}

	// Step 3: trim oldest Steps one by one, recording OmittedSteps.
	for len(out.Steps) > 0 && len(data) > limit {
		out.Steps = out.Steps[1:]
		out.OmittedSteps++
		data, err = json.Marshal(out)
		if err != nil {
			return nil, err
		}
	}
	if len(data) <= limit {
		return data, nil
	}

	// Step 4: drop PhaseDurations.
	if len(out.PhaseDurations) > 0 {
		out.PhaseDurations = nil
		data, err = json.Marshal(out)
		if err != nil {
			return nil, err
		}
		if len(data) <= limit {
			return data, nil
		}
	}

	// Step 5: truncate FailedStep.Error and top-level Error.
	const ellipsis = "..."
	if out.FailedStep != nil && len(out.FailedStep.Error) > 256 {
		out.FailedStep.Error = truncateTail(out.FailedStep.Error, 256, ellipsis)
		data, err = json.Marshal(out)
		if err != nil {
			return nil, err
		}
		if len(data) <= limit {
			return data, nil
		}
	}
	if len(out.Error) > 256 {
		out.Error = truncateHead(out.Error, 256)
		data, err = json.Marshal(out)
		if err != nil {
			return nil, err
		}
		if len(data) <= limit {
			return data, nil
		}
	}

	// Step 6: if still over limit (e.g., huge ResolvedEnv.Runtime or many overlays),
	// strip non-essential runtime details before dropping overlays.
	if out.ResolvedEnv != nil && len(data) > limit {
		out.ResolvedEnv.Runtime = envspec.RuntimeSpec{}
		data, err = json.Marshal(out)
		if err != nil {
			return nil, err
		}
		if len(data) <= limit {
			return data, nil
		}
	}

	// Step 7: hard fallback keeping phase + error + buildKey/image.
	minimal := minimalBuildResult(out, limit)
	data, err = json.Marshal(minimal)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// minimalBuildResult keeps only the phase, error, keys, and image of out. A
// success whose overlays it would drop becomes a failure: overlays reach
// the WorkspaceSetupJob only through the termination log, and a success
// without them would publish nothing and look complete.
func minimalBuildResult(out BuildResult, limit int) BuildResult {
	minimal := BuildResult{
		Phase:        out.Phase,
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
		if n := len(out.ResolvedEnv.Overlays); n > 0 && minimal.Phase == BuildPhaseSucceeded {
			minimal.Phase = BuildPhaseFailed
			minimal.Error = fmt.Sprintf(
				"the build result with %d overlays does not fit the %d-byte termination log; use fewer overlays",
				n,
				limit,
			)
		}
	}
	if out.FailedStep != nil {
		minimal.FailedStep = &FailedStepDetail{
			Name:  truncateHead(out.FailedStep.Name, 128),
			Error: truncateHead(out.FailedStep.Error, 200),
		}
	}

	return minimal
}

func trimFailedStepLogTail(out *BuildResult, limit int) ([]byte, error) {
	const prefix = "...(truncated)\n"
	tail := out.FailedStep.LogTail

	for len(tail) > 0 {
		data, err := json.Marshal(out)
		if err != nil {
			return nil, err
		}
		if len(data) <= limit {
			return data, nil
		}
		excess := len(data) - limit
		// Trim at least excess + prefix len, or halve remaining tail.
		drop := max(excess+len(prefix), len(tail)/2)
		if drop >= len(tail) {
			out.FailedStep.LogTail = ""
			return json.Marshal(out)
		}
		tail = tail[drop:]
		out.FailedStep.LogTail = prefix + tail
	}
	return json.Marshal(out)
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
		out.PhaseDurations = make(map[string]int64, len(res.PhaseDurations))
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
