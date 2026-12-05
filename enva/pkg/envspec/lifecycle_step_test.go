package envspec

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestLifecycleStep(t *testing.T) {
	t.Parallel()

	t.Run("accepts a step gated to an OS", func(t *testing.T) {
		t.Parallel()

		spec := minimalSpec()
		spec.Platform.OS = ""
		spec.UserSpace = &UserSpec{
			Setup: []LifecycleStep{
				{
					OS:  OSWindows,
					Run: "winget install Git.Git",
				},
				{
					Run: "git --version",
				},
			},
		}
		assert.NoError(t, spec.Validate())
	})

	t.Run("rejects an invalid OS gate", func(t *testing.T) {
		t.Parallel()

		spec := minimalSpec()
		spec.UserSpace = &UserSpec{
			Maintenance: []LifecycleStep{
				{
					OS:  "plan9",
					Run: "pkg update",
				},
			},
		}
		requireFieldError(t, spec.Validate(), "userSpace.maintenance[0].os", RuleEnum)
	})
}
