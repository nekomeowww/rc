package envspec

import (
	"testing"
)

func TestEnvValue(t *testing.T) {
	t.Parallel()

	t.Run("rejects an invalid env value", func(t *testing.T) {
		t.Parallel()

		badType := minimalSpec()
		badType.Runtime.Env = map[string]EnvValue{
			testEnvFoo: {
				Type:  "vault",
				Value: testEnvBar,
			},
		}
		requireFieldError(t, badType.Validate(), `runtime.env["FOO"].type`, RuleEnum)

		emptyVal := minimalSpec()
		emptyVal.Runtime.Env = map[string]EnvValue{
			testEnvFoo: {
				Type:  EnvValueTypeLiteral,
				Value: "",
			},
		}
		requireFieldError(t, emptyVal.Validate(), `runtime.env["FOO"].value`, RuleRequired)
	})

	t.Run("rejects an invalid variable name", func(t *testing.T) {
		t.Parallel()

		spec := minimalSpec()
		spec.Runtime.Env = map[string]EnvValue{
			"1FOO": {
				Type:  EnvValueTypeLiteral,
				Value: testEnvBar,
			},
		}
		requireFieldError(t, spec.Validate(), `runtime.env["1FOO"]`, RuleFormat)
	})
}
