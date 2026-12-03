package envspec

// RuntimeSpec describes runtime process environment, PATH prepends, and interactive shell hooks.
type RuntimeSpec struct {
	Workdir     string              `json:"workdir,omitempty" yaml:"workdir,omitempty"`
	Env         map[string]EnvValue `json:"env,omitempty" yaml:"env,omitempty"`
	PathPrepend []string            `json:"pathPrepend,omitempty" yaml:"pathPrepend,omitempty"`
	ShellHook   string              `json:"shellHook,omitempty" yaml:"shellHook,omitempty"`
}
