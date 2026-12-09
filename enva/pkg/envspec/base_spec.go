package envspec

import (
	"errors"
	"fmt"
	"strings"
)

// BaseSpec selects the base Runner Image by catalog preset or explicit OCI image reference.
type BaseSpec struct {
	Preset string `json:"preset,omitempty" jsonschema:"minLength=1" yaml:"preset,omitempty"`
	Image  string `json:"image,omitempty"  jsonschema:"minLength=1" yaml:"image,omitempty"`
}

// ResolveImageRef resolves the image reference the EnvSpec builds on: its base
// image, or the presets entry for its base preset.
func (b BaseSpec) ResolveImageRef(presets map[string]string) (string, error) {
	if image := strings.TrimSpace(b.Image); image != "" {
		return image, nil
	}

	if strings.TrimSpace(b.Preset) != "" {
		if image := strings.TrimSpace(presets[b.Preset]); image != "" {
			return image, nil
		}

		return "", fmt.Errorf("base preset %q not found in BasePresets catalog", b.Preset)
	}

	return "", errors.New("base must specify either image or preset")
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
