package envspec

// ResolvedOverlay is a resolved, mountable read-only overlay artifact.
type ResolvedOverlay struct {
	Name       string          `json:"name"                 yaml:"name"`
	Image      string          `json:"image"                yaml:"image"`
	MountPath  string          `json:"mountPath"            yaml:"mountPath"`
	SubPath    string          `json:"subPath,omitempty"    yaml:"subPath,omitempty"`
	Default    bool            `json:"default,omitempty"    yaml:"default,omitempty"`
	Activation *ActivationSpec `json:"activation,omitempty" yaml:"activation,omitempty"`
}
