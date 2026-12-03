package envspec

// UserSpec describes mutable user-space tools, dotfiles, inline files, and lifecycle scripts.
type UserSpec struct {
	ToolManager ToolManager       `json:"toolManager,omitempty" yaml:"toolManager,omitempty"`
	Tools       map[string]string `json:"tools,omitempty" yaml:"tools,omitempty"`
	Dotfiles    *DotfilesSpec     `json:"dotfiles,omitempty" yaml:"dotfiles,omitempty"`
	Files       []InlineFile      `json:"files,omitempty" yaml:"files,omitempty"`
	Setup       []LifecycleStep   `json:"setup,omitempty" yaml:"setup,omitempty"`
	Maintenance []LifecycleStep   `json:"maintenance,omitempty" yaml:"maintenance,omitempty"`
}
