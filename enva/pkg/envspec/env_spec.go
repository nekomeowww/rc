package envspec

import (
	"bytes"
	"encoding/json"
	"fmt"

	"go.yaml.in/yaml/v4"
)

// EnvSpec is a strictly single-container, deterministic filesystem and process-env recipe.
type EnvSpec struct {
	SchemaVersion SchemaVersion `json:"schemaVersion" yaml:"schemaVersion"`
	Platform      PlatformSpec  `json:"platform" yaml:"platform"`
	Base          BaseSpec      `json:"base" yaml:"base"`
	System        *SystemSpec   `json:"system,omitempty" yaml:"system,omitempty"`
	Overlays      []OverlayRef  `json:"overlays,omitempty" yaml:"overlays,omitempty"`
	UserSpace     *UserSpec     `json:"userSpace,omitempty" yaml:"userSpace,omitempty"`
	Runtime       RuntimeSpec   `json:"runtime,omitempty" yaml:"runtime,omitempty"`
}

// ParseJSON decodes a JSON EnvSpec strictly (rejecting unknown fields and system.dockerfile).
func ParseJSON(data []byte) (*EnvSpec, error) {
	var spec EnvSpec
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&spec); err != nil {
		return nil, fmt.Errorf("parse envspec json: %w", err)
	}
	return &spec, nil
}

// ParseYAML decodes a YAML EnvSpec strictly (rejecting unknown fields and system.dockerfile).
func ParseYAML(data []byte) (*EnvSpec, error) {
	var spec EnvSpec
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&spec); err != nil {
		return nil, fmt.Errorf("parse envspec yaml: %w", err)
	}
	return &spec, nil
}
