package report

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEncodeApplyTerminationLog(t *testing.T) {
	t.Parallel()

	t.Run("preserves typed failure reason and moves activation on failure", func(t *testing.T) {
		t.Parallel()

		res := ApplyResult{
			Steps: []BuildStepSummary{
				{Name: "step-1", Status: StepStatusCompleted},
			},
			Activation: Activation{
				PathPrepend: []string{"/opt/example/envs/py/bin"},
			},
			FailureReason: ApplyFailureReasonEmptyPrefix,
			Error:         "the EnvSpec left the Prefix environment's directory empty: /opt/example/envs/empty",
		}
		data, err := EncodeApplyTerminationLog(res)
		require.NoError(t, err)
		assert.LessOrEqual(t, len(data), MaxTerminationLogBytes)

		var decoded ApplyTerminationLog

		require.NoError(t, json.Unmarshal(data, &decoded))
		assert.Equal(t, ApplyFailureReasonEmptyPrefix, decoded.FailureReason)
		assert.True(t, decoded.ActivationInLog)
		assert.True(t, decoded.Activation.IsZero())
	})

	t.Run("moves oversized activation to ActivationInLog", func(t *testing.T) {
		t.Parallel()

		env := make(map[string]string, 40)
		for i := range 40 {
			env[fmt.Sprintf("CUDA_VAR_%02d", i)] = strings.Repeat("v", 120)
		}

		res := ApplyResult{
			Steps: []BuildStepSummary{
				{Name: "overlay-py", Status: StepStatusCompleted},
			},
			Activation: Activation{
				Env: env,
			},
		}
		data, err := EncodeApplyTerminationLog(res)
		require.NoError(t, err)
		assert.LessOrEqual(t, len(data), MaxTerminationLogBytes)

		var decoded ApplyTerminationLog

		require.NoError(t, json.Unmarshal(data, &decoded))
		assert.True(t, decoded.ActivationInLog)
		assert.True(t, decoded.Activation.IsZero())
		assert.Len(t, decoded.Steps, 1)
	})

	t.Run("trims long failed step log tail to fit", func(t *testing.T) {
		t.Parallel()

		res := ApplyResult{
			FailedStep: &FailedStep{
				Name:    "install",
				Error:   "exit status 1",
				LogTail: strings.Repeat("a", 8000) + "FINAL_ERROR_LINE",
			},
		}
		data, err := EncodeApplyTerminationLog(res)
		require.NoError(t, err)
		assert.LessOrEqual(t, len(data), MaxTerminationLogBytes)

		var decoded ApplyTerminationLog

		require.NoError(t, json.Unmarshal(data, &decoded))
		require.NotNil(t, decoded.FailedStep)
		assert.Contains(t, decoded.FailedStep.LogTail, "FINAL_ERROR_LINE")
	})
}

func TestWriteAndReadApplyResultRecord(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer

	buf.WriteString("{\"phase\":\"build_steps\",\"step\":\"a\",\"status\":\"started\"}\n")
	buf.WriteString("plain log line\n")

	want := ApplyResult{
		Steps: []BuildStepSummary{
			{Name: "overlay-py", Status: StepStatusCompleted},
		},
		Activation: Activation{
			PathPrepend: []string{"/opt/example/envs/py/bin"},
			Env:         map[string]string{"CONDA_PREFIX": "/opt/example/envs/py"},
		},
		FailureReason: ApplyFailureReasonEmptyPrefix,
		Error:         "empty prefix",
	}
	require.NoError(t, WriteApplyResultRecord(&buf, want))

	got, err := ReadApplyResultRecord(&buf)
	require.NoError(t, err)
	assert.Equal(t, &want, got)
}
