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

	t.Run("accepts valid workdirs", func(t *testing.T) {
		t.Parallel()

		for _, workdir := range []string{
			"",
			"~",
			"~/.config",
			"/workspace",
			"/workspace/app",
			"/opt/tools",
			"subdir",
			"a/b",
		} {
			spec := minimalSpec()
			spec.UserSpace = &UserSpec{
				Setup: []LifecycleStep{
					{
						Workdir: workdir,
						Run:     "echo ok",
					},
				},
			}
			assert.NoError(t, spec.Validate(), "workdir %q", workdir)
		}
	})

	t.Run("rejects escaping or non-slash workdirs", func(t *testing.T) {
		t.Parallel()

		for _, workdir := range []string{
			`..\..\escape`,
			`~/..\..\escape`,
			`/workspace/..\..\escape`,
			`C:\Windows`,
			"C:escape",
			"../escape",
			"~/../escape",
			"/workspace/../etc",
			"a\x00b",
		} {
			spec := minimalSpec()
			spec.UserSpace = &UserSpec{
				Setup: []LifecycleStep{
					{
						Workdir: workdir,
						Run:     "echo ok",
					},
				},
			}
			requireFieldError(t, spec.Validate(), "userSpace.setup[0].workdir", RulePath)
		}
	})
}
