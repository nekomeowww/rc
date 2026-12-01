package envbuilder

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/pkg/envspec"
)

func TestProgressEmitterWritesNDJSON(t *testing.T) {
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
		Phase:      "build_bake",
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
}

func TestEncodeTerminationLogPriorityTrimming(t *testing.T) {
	steps := make([]BuildStepSummary, 0, 30)
	for i := range 30 {
		steps = append(steps, BuildStepSummary{
			Name:       fmt.Sprintf("step-%02d-install-toolchain-component", i),
			Status:     StepStatusCompleted,
			Cached:     i%2 == 0,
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
			CachedSteps: 15,
			TotalSteps:  30,
		},
		PhaseDurations: map[string]int64{
			"head_check": 42,
			"build_bake": 12500,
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
}

func TestEncodeTerminationLogSmallResultUnchanged(t *testing.T) {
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
}
