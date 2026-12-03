package envspec

// InlineFile describes a non-sensitive configuration file materialized under ~/* or /workspace/*.
type InlineFile struct {
	Path      string `json:"path" yaml:"path" jsonschema:"minLength=3"`
	Content   string `json:"content" yaml:"content"`
	Mode      string `json:"mode,omitempty" yaml:"mode,omitempty" jsonschema:"pattern=^[0-7]{3,4}$"`
	Overwrite bool   `json:"overwrite,omitempty" yaml:"overwrite,omitempty"`
}
