package envspec

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"go.yaml.in/yaml/v4"
)

// EnvSpec is a strictly single-container, deterministic filesystem and process-env recipe.
type EnvSpec struct {
	SchemaVersion SchemaVersion `json:"schemaVersion"       yaml:"schemaVersion"`
	Platform      PlatformSpec  `json:"platform"            yaml:"platform"`
	Base          BaseSpec      `json:"base"                yaml:"base"`
	System        *SystemSpec   `json:"system,omitempty"    yaml:"system,omitempty"`
	Overlays      []OverlayRef  `json:"overlays,omitempty"  yaml:"overlays,omitempty"`
	UserSpace     *UserSpec     `json:"userSpace,omitempty" yaml:"userSpace,omitempty"`
	Runtime       RuntimeSpec   `json:"runtime,omitempty"   yaml:"runtime,omitempty"`
}

// ParseJSON decodes a JSON EnvSpec strictly (rejecting unknown fields and system.dockerfile) and validates it.
func ParseJSON(data []byte) (*EnvSpec, error) {
	var spec EnvSpec

	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()

	err := dec.Decode(&spec)
	if err != nil {
		return nil, fmt.Errorf("parse envspec json: %w", err)
	}

	err = spec.Validate()
	if err != nil {
		return nil, err
	}

	return &spec, nil
}

// ParseYAML decodes a YAML EnvSpec strictly (rejecting unknown fields and system.dockerfile) and validates it.
func ParseYAML(data []byte) (*EnvSpec, error) {
	var spec EnvSpec

	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)

	err := dec.Decode(&spec)
	if err != nil {
		return nil, fmt.Errorf("parse envspec yaml: %w", err)
	}

	err = spec.Validate()
	if err != nil {
		return nil, err
	}

	return &spec, nil
}

// Validate checks that the EnvSpec conforms to all EnvSpec v1 schema and
// security invariants. It reports every violation it finds as a *FieldError,
// joined with errors.Join.
func (s *EnvSpec) Validate() error {
	if s == nil {
		return errors.New("envspec is nil")
	}

	// The other rules are those of EnvSpec v1, so a spec of another schema
	// version is not checked against them.
	if !s.SchemaVersion.Valid() {
		return enumError(fieldPath("schemaVersion"), schemaVersionValues, s.SchemaVersion)
	}

	var errs []error

	errs = append(errs, s.Platform.validate("platform"))

	errs = append(errs, s.Base.validate("base"))

	if s.System != nil {
		errs = append(errs, s.System.validate("system"))
	}

	errs = append(errs, validateOverlays("overlays", s.Overlays))
	if s.UserSpace != nil {
		errs = append(errs, s.UserSpace.validate("userSpace"))
	}

	errs = append(errs, s.Runtime.validate("runtime"))

	return errors.Join(errs...)
}
