package builder

import (
	"maps"

	"github.com/nekomeowww/rc/enva/pkg/envspec"
)

// Activation is how a shell activates an environment Apply replayed. It
// is derived from what Apply installed, never written in the EnvSpec.
type Activation struct {
	// PathPrepend lists the directories to put before PATH, in order.
	PathPrepend []string `json:"pathPrepend,omitempty"`
	// Env holds the variables to set.
	Env map[string]string `json:"env,omitempty"`
	// ShellHooks lists the scripts a shell sources, in order.
	ShellHooks []string `json:"shellHooks,omitempty"`
}

// add appends the activation of one overlay to a.
func (a *Activation) add(spec *envspec.ActivationSpec) {
	if spec == nil {
		return
	}
	a.PathPrepend = append(a.PathPrepend, spec.PathPrepend...)
	a.addEnv(spec.Env)
	if spec.ShellHookPath != "" {
		a.ShellHooks = append(a.ShellHooks, spec.ShellHookPath)
	}
}

// addEnv sets the variables of env in a, replacing earlier values.
func (a *Activation) addEnv(env map[string]string) {
	if len(env) == 0 {
		return
	}
	if a.Env == nil {
		a.Env = make(map[string]string)
	}
	maps.Copy(a.Env, env)
}
