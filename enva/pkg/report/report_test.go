package report

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/envspec"
)

func TestProgress(t *testing.T) {
	t.Parallel()

	t.Run("writes one JSON record per event", func(t *testing.T) {
		t.Parallel()

		var buf bytes.Buffer

		progress := NewProgress(&buf)

		progress.Emit(ProgressEvent{
			Phase:   PhaseHeadCheck,
			Step:    "registry-head",
			Status:  StepStatusCached,
			Message: "cache hit",
		})
		progress.Emit(ProgressEvent{
			Phase:    PhaseBuildSteps,
			Step:     "apt-install",
			Status:   StepStatusFailed,
			Duration: 1200 * time.Millisecond,
			Error:    "exit status 1",
		})

		lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
		require.Len(t, lines, 2)

		var cached map[string]any

		require.NoError(t, json.Unmarshal([]byte(lines[0]), &cached))
		assert.Equal(t, "head_check", cached["phase"])
		assert.Equal(t, "cached", cached["status"])
		assert.Equal(t, "cache hit", cached["msg"])
		assert.NotEmpty(t, cached["time"])

		var failed map[string]any

		require.NoError(t, json.Unmarshal([]byte(lines[1]), &failed))
		assert.Equal(t, "ERROR", failed["level"])
		assert.InDelta(t, 1200, failed["durationMs"], 0)
		assert.Equal(t, "exit status 1", failed["error"])
	})

	t.Run("discards events without a writer", func(t *testing.T) {
		t.Parallel()

		NewProgress(nil).Emit(ProgressEvent{
			Phase: PhaseTotal,
		})
		(*Progress)(nil).Emit(ProgressEvent{
			Phase: PhaseTotal,
		})
	})
}

func TestEncodeTerminationLog(t *testing.T) {
	t.Parallel()

	t.Run("trims by priority to fit", func(t *testing.T) {
		t.Parallel()

		steps := make([]BuildStepSummary, 0, 30)
		for i := range 30 {
			steps = append(steps, BuildStepSummary{
				Name:       fmt.Sprintf("step-%02d-install-toolchain-component", i),
				Status:     StepStatusCompleted,
				DurationMs: int64(i * 100),
			})
		}

		res := BuildResult{
			Outcome: OutcomeFailed,
			ResolvedEnv: &envspec.ResolvedEnv{
				BuildKey:    "abcdef0123456789",
				ContentHash: "9876543210fedcba",
				Image:       "registry.example.com/rc/envs/app@sha256:deadbeef",
			},
			Steps: steps,
			FailedStep: &FailedStep{
				Name:    "install-feature-go",
				Error:   "exit code 1",
				LogTail: strings.Repeat("build error log line with details\n", 300),
			},
			CacheStats: CacheStats{
				TotalSteps: 30,
			},
			PhaseDurations: map[Phase]int64{
				"head_check":   42,
				"build_system": 12500,
			},
			Error: "build failed at install-feature-go",
		}

		encoded, err := EncodeTerminationLog(res)
		require.NoError(t, err)
		assert.LessOrEqual(t, len(encoded), MaxTerminationLogBytes)

		var decoded BuildResult

		require.NoError(t, json.Unmarshal(encoded, &decoded))
		assert.Equal(t, OutcomeFailed, decoded.Outcome)
		assert.LessOrEqual(t, len(decoded.Steps), MaxBuildResultSteps)
		assert.GreaterOrEqual(t, decoded.OmittedSteps, 10)
		require.NotNil(t, decoded.FailedStep)
		assert.Equal(t, "install-feature-go", decoded.FailedStep.Name)
		require.NotNil(t, decoded.ResolvedEnv)
		assert.Equal(t, "abcdef0123456789", decoded.ResolvedEnv.BuildKey)
	})

	t.Run("leaves a small result unchanged", func(t *testing.T) {
		t.Parallel()

		res := BuildResult{
			Outcome: OutcomeSucceeded,
			ResolvedEnv: &envspec.ResolvedEnv{
				BuildKey:    "bk123",
				ContentHash: "ch456",
				Image:       "registry.example.com/rc/envs/app@sha256:1234",
			},
			CacheStats: CacheStats{
				RegistryHeadHit: true,
			},
		}

		encoded, err := EncodeTerminationLog(res)
		require.NoError(t, err)
		assert.LessOrEqual(t, len(encoded), MaxTerminationLogBytes)

		var decoded BuildResult

		require.NoError(t, json.Unmarshal(encoded, &decoded))
		assert.Equal(t, OutcomeSucceeded, decoded.Outcome)
		assert.True(t, decoded.CacheStats.RegistryHeadHit)
		assert.Equal(t, 0, decoded.OmittedSteps)
	})

	// ROOT CAUSE:
	//
	// When a result did not fit the 4 KiB termination log, the last fallback
	// in EncodeTerminationLog kept the image and dropped the overlays.
	// The job succeeded and published no overlays.
	//
	// The result now fails with an error naming the overlay count.
	t.Run("fails instead of dropping overlays", func(t *testing.T) {
		t.Parallel()

		// Overlays only reach the WorkspaceSetupJob through the termination
		// log; a success without them would publish nothing and look fine.
		overlays := make([]envspec.ResolvedOverlay, 0, 12)
		for i := range 12 {
			overlays = append(overlays, envspec.ResolvedOverlay{
				Name:      fmt.Sprintf("overlay-%d", i),
				Image:     "registry.example.com/setups/overlay@sha256:" + strings.Repeat("a", 64),
				MountPath: fmt.Sprintf("/opt/rc/envs/overlay-%d", i),
				Activation: &envspec.ActivationSpec{
					PathPrepend: []string{
						fmt.Sprintf("/opt/rc/envs/overlay-%d/bin", i),
					},
					// About the size of a pixi shell-hook environment.
					Env: map[string]string{
						"CONDA_PREFIX":            fmt.Sprintf("/opt/rc/envs/overlay-%d/.pixi/envs/default", i),
						"PIXI_PROJECT_MANIFEST":   fmt.Sprintf("/opt/rc/envs/overlay-%d/pixi.toml", i),
						"PIXI_WORKSPACE_MANIFEST": fmt.Sprintf("/opt/rc/envs/overlay-%d/pixi.toml", i),
						"PIXI_PROJECT_ROOT":       fmt.Sprintf("/opt/rc/envs/overlay-%d", i),
					},
				},
			})
		}

		data, err := EncodeTerminationLog(BuildResult{
			Outcome: OutcomeSucceeded,
			ResolvedEnv: &envspec.ResolvedEnv{
				Image:    "registry.example.com/envs/app@sha256:" + strings.Repeat("b", 64),
				Overlays: overlays,
			},
		})
		require.NoError(t, err)
		require.LessOrEqual(t, len(data), MaxTerminationLogBytes)

		var res BuildResult

		require.NoError(t, json.Unmarshal(data, &res))
		assert.Equal(t, OutcomeFailed, res.Outcome)
		assert.Contains(t, res.Error, "overlays")
	})
}
