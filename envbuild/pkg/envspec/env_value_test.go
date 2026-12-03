package envspec_test

import (
	"testing"

	"github.com/nekomeowww/rc/envbuild/pkg/envspec"
)

func TestEnvValue(t *testing.T) {
	t.Parallel()

	t.Run("rejects an invalid env value", func(t *testing.T) {
		t.Parallel()

		badType := minimalSpec()
		badType.Runtime.Env = map[string]envspec.EnvValue{
			testEnvFoo: {
				Type:  "vault",
				Value: testEnvBar,
			},
		}
		requireFieldError(t, badType.Validate(), `runtime.env["FOO"].type`, envspec.RuleEnum)

		emptyVal := minimalSpec()
		emptyVal.Runtime.Env = map[string]envspec.EnvValue{
			testEnvFoo: {
				Type:  envspec.EnvValueTypeLiteral,
				Value: "",
			},
		}
		requireFieldError(t, emptyVal.Validate(), `runtime.env["FOO"].value`, envspec.RuleRequired)
	})

	t.Run("rejects an invalid variable name", func(t *testing.T) {
		t.Parallel()

		spec := minimalSpec()
		spec.Runtime.Env = map[string]envspec.EnvValue{
			"1FOO": {
				Type:  envspec.EnvValueTypeLiteral,
				Value: testEnvBar,
			},
		}
		requireFieldError(t, spec.Validate(), `runtime.env["1FOO"]`, envspec.RuleFormat)
	})
}
