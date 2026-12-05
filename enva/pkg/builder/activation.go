package builder

import (
	"maps"

	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/report"
)

// Activation is how a shell activates an environment Apply replayed. It
// is derived from what Apply installed, never written in the EnvSpec.
type Activation = report.Activation

// addActivation appends the activation of one overlay to a.
func addActivation(a *Activation, spec *envspec.ActivationSpec) {
	if spec == nil {
		return
	}
	a.PathPrepend = append(a.PathPrepend, spec.PathPrepend...)
	addActivationEnv(a, spec.Env)
	if spec.ShellHookPath != "" {
		a.ShellHooks = append(a.ShellHooks, spec.ShellHookPath)
	}
}

// addActivationEnv sets the variables of env in a, replacing earlier values.
func addActivationEnv(a *Activation, env map[string]string) {
	if len(env) == 0 {
		return
	}
	if a.Env == nil {
		a.Env = make(map[string]string)
	}
	maps.Copy(a.Env, env)
}
