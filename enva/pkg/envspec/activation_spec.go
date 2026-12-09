package envspec

// ActivationSpec describes how a mounted overlay activates into the runtime process environment.
type ActivationSpec struct {
	PathPrepend   []string          `json:"pathPrepend,omitempty"   yaml:"pathPrepend,omitempty"`
	Env           map[string]string `json:"env,omitempty"           yaml:"env,omitempty"`
	JupyterPath   string            `json:"jupyterPath,omitempty"   yaml:"jupyterPath,omitempty"`
	ShellHookPath string            `json:"shellHookPath,omitempty" yaml:"shellHookPath,omitempty"`
}
