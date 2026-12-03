package envspec

// DevContainerFeature references an OCI Dev Container Feature and its typed options.
type DevContainerFeature struct {
	Ref  string                 `json:"ref" yaml:"ref"`
	With map[string]OptionValue `json:"with,omitempty" yaml:"with,omitempty"`
}
