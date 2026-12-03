package envspec

// LifecycleStep describes an initialization or maintenance shell step.
type LifecycleStep struct {
	Name    string              `json:"name,omitempty" yaml:"name,omitempty"`
	Workdir string              `json:"workdir,omitempty" yaml:"workdir,omitempty"`
	Timeout string              `json:"timeout,omitempty" yaml:"timeout,omitempty"`
	Env     map[string]EnvValue `json:"env,omitempty" yaml:"env,omitempty"`
	Run     string              `json:"run" yaml:"run"`
}
