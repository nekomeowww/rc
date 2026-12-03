package envspec

import (
	"strings"
)

// BaseSpec selects the base Runner Image by catalog preset or explicit OCI image reference.
type BaseSpec struct {
	Preset string `json:"preset,omitempty" yaml:"preset,omitempty" jsonschema:"minLength=1"`
	Image  string `json:"image,omitempty" yaml:"image,omitempty" jsonschema:"minLength=1"`
}

func (b BaseSpec) validate(at fieldPath) error {
	hasPreset := strings.TrimSpace(b.Preset) != ""
	hasImage := strings.TrimSpace(b.Image) != ""
	if !hasPreset && !hasImage {
		return newFieldError(at, RuleExclusive, "must specify either preset or image")
	}
	if hasPreset && hasImage {
		return newFieldError(at, RuleExclusive, "must not specify both preset and image")
	}
	return nil
}
