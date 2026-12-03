package report

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/envbuild/pkg/envspec"
)

func TestProgressEmitter(t *testing.T) {
	t.Run("writes NDJSON", func(t *testing.T) {
		var buf bytes.Buffer
		var received []ProgressEvent

		emitter := NewProgressEmitter(&buf, func(ev ProgressEvent) {
			received = append(received, ev)
		})

		emitter.Emit(ProgressEvent{
			Phase:   "head_check",
			Step:    "registry-head",
			Status:  StepStatusCached,
			Cached:  true,
			Message: "cache hit",
		})
		emitter.Emit(ProgressEvent{
			Phase:      "build_system",
			Step:       "apt-install",
			Status:     StepStatusCompleted,
			DurationMs: 1200,
		})

		require.Len(t, received, 2)
		lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
		require.Len(t, lines, 2)

		var decoded ProgressEvent
		require.NoError(t, json.Unmarshal([]byte(lines[0]), &decoded))
		assert.Equal(t, "head_check", decoded.Phase)
		assert.True(t, decoded.Cached)
		assert.False(t, decoded.Timestamp.IsZero())
	})
}

func TestEncodeTerminationLog(t *testing.T) {
	t.Run("trims by priority to fit", func(t *testing.T) {
		steps := make([]BuildStepSummary, 0, 30)
		for i := range 30 {
			steps = append(steps, BuildStepSummary{
				Name:       fmt.Sprintf("step-%02d-install-toolchain-component", i),
				Status:     StepStatusCompleted,
				DurationMs: int64(i * 100),
			})
		}

		res := BuildResult{
			Phase: BuildPhaseFailed,
			ResolvedEnv: &envspec.ResolvedEnv{
				BuildKey:    "abcdef0123456789",
				ContentHash: "9876543210fedcba",
				Image:       "registry.example.com/rc/envs/app@sha256:deadbeef",
			},
			Steps: steps,
			FailedStep: &FailedStepDetail{
				Name:    "install-feature-go",
				Error:   "exit code 1",
				LogTail: strings.Repeat("build error log line with details\n", 300),
			},
			CacheStats: BuildCacheStats{
				TotalSteps: 30,
			},
			PhaseDurations: map[string]int64{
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
		assert.Equal(t, BuildPhaseFailed, decoded.Phase)
		assert.LessOrEqual(t, len(decoded.Steps), MaxBuildResultSteps)
		assert.GreaterOrEqual(t, decoded.OmittedSteps, 10)
		require.NotNil(t, decoded.FailedStep)
		assert.Equal(t, "install-feature-go", decoded.FailedStep.Name)
		require.NotNil(t, decoded.ResolvedEnv)
		assert.Equal(t, "abcdef0123456789", decoded.ResolvedEnv.BuildKey)
	})

	t.Run("leaves a small result unchanged", func(t *testing.T) {
		res := BuildResult{
			Phase: BuildPhaseSucceeded,
			ResolvedEnv: &envspec.ResolvedEnv{
				BuildKey:    "bk123",
				ContentHash: "ch456",
				Image:       "registry.example.com/rc/envs/app@sha256:1234",
			},
			CacheStats: BuildCacheStats{
				RegistryHeadHit: true,
			},
		}

		encoded, err := EncodeTerminationLog(res)
		require.NoError(t, err)
		assert.LessOrEqual(t, len(encoded), MaxTerminationLogBytes)

		var decoded BuildResult
		require.NoError(t, json.Unmarshal(encoded, &decoded))
		assert.Equal(t, BuildPhaseSucceeded, decoded.Phase)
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
				MountPath: fmt.Sprintf("/opt/rc/setups/overlay-%d", i),
				Activation: &envspec.ActivationSpec{
					PathPrepend: []string{
						fmt.Sprintf("/opt/rc/setups/overlay-%d/bin", i),
					},
					// About the size of a pixi shell-hook environment.
					Env: map[string]string{
						"CONDA_PREFIX":            fmt.Sprintf("/opt/rc/setups/overlay-%d/.pixi/envs/default", i),
						"PIXI_PROJECT_MANIFEST":   fmt.Sprintf("/opt/rc/setups/overlay-%d/pixi.toml", i),
						"PIXI_WORKSPACE_MANIFEST": fmt.Sprintf("/opt/rc/setups/overlay-%d/pixi.toml", i),
						"PIXI_PROJECT_ROOT":       fmt.Sprintf("/opt/rc/setups/overlay-%d", i),
					},
				},
			})
		}
		data, err := EncodeTerminationLog(BuildResult{
			Phase: BuildPhaseSucceeded,
			ResolvedEnv: &envspec.ResolvedEnv{
				Image:    "registry.example.com/envs/app@sha256:" + strings.Repeat("b", 64),
				Overlays: overlays,
			},
		})
		require.NoError(t, err)
		require.LessOrEqual(t, len(data), MaxTerminationLogBytes)

		var res BuildResult
		require.NoError(t, json.Unmarshal(data, &res))
		assert.Equal(t, BuildPhaseFailed, res.Phase)
		assert.Contains(t, res.Error, "overlays")
	})
}
