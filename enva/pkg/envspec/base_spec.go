package envspec

import (
	"errors"
	"fmt"
	"strings"
)

// BaseSpec selects the base Runner Image by catalog preset or explicit OCI image reference.
type BaseSpec struct {
	Preset string `json:"preset,omitempty" yaml:"preset,omitempty" jsonschema:"minLength=1"`
	Image  string `json:"image,omitempty" yaml:"image,omitempty" jsonschema:"minLength=1"`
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
