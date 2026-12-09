package envspec

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"go.yaml.in/yaml/v4"
)

// SystemSpec describes immutable image-build mutations layered onto the base image.
type SystemSpec struct {
	PackageManager PackageManager `json:"packageManager,omitempty" yaml:"packageManager,omitempty"`
	Packages       []string       `json:"packages,omitempty"       yaml:"packages,omitempty"`
	Layers         []SystemLayer  `json:"layers,omitempty"         yaml:"layers,omitempty"`
	// NOTICE: there is no Dockerfile source: the in-place builder runs shell
	// steps, not a Dockerfile frontend (see docs/adr/0014-build-envspecs-with-workspace-setup-jobs.md).
	Env map[string]EnvValue `json:"env,omitempty" yaml:"env,omitempty"`
}

// UnmarshalJSON decodes SystemSpec strictly and rejects the V1-disallowed dockerfile field.
func (s *SystemSpec) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		return nil
	}

	var raw map[string]json.RawMessage

	err := json.Unmarshal(trimmed, &raw)
	if err != nil {
		return fmt.Errorf("unmarshal: %w", err)
	}

	for k := range raw {
		if strings.EqualFold(k, "dockerfile") {
			return errDockerfileUnsupported()
		}
	}

	type systemAlias SystemSpec

	var alias systemAlias

	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()

	err = dec.Decode(&alias)
	if err != nil {
		return fmt.Errorf("decode: %w", err)
	}

	*s = SystemSpec(alias)

	return nil
}

// UnmarshalYAML decodes SystemSpec strictly and rejects the V1-disallowed dockerfile field.
func (s *SystemSpec) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(value.Content); i += 2 {
			if strings.EqualFold(value.Content[i].Value, "dockerfile") {
				return errDockerfileUnsupported()
			}
		}
	}

	var buf bytes.Buffer

	enc := yaml.NewEncoder(&buf)

	err := enc.Encode(value)
	if err != nil {
		return fmt.Errorf("encode: %w", err)
	}

	err = enc.Close()
	if err != nil {
		return fmt.Errorf("close: %w", err)
	}

	type systemAlias SystemSpec

	var alias systemAlias

	dec := yaml.NewDecoder(&buf)
	dec.KnownFields(true)

	err = dec.Decode(&alias)
	if err != nil {
		return fmt.Errorf("decode: %w", err)
	}

	*s = SystemSpec(alias)

	return nil
}

func errDockerfileUnsupported() error {
	return fmt.Errorf(
		"system.dockerfile is not supported in %s; use system.layers run steps",
		SchemaVersionV1,
	)
}

func (s *SystemSpec) validate(at fieldPath) error {
	var errs []error
	if s.PackageManager != "" && !s.PackageManager.Valid() {
		errs = append(errs, enumError(at.Field("packageManager"), packageManagerValues, s.PackageManager))
	}

	for i, pkg := range s.Packages {
		if strings.TrimSpace(pkg) == "" {
			errs = append(errs, newFieldError(at.Field("packages").Index(i), RuleRequired, "must not be empty"))
		}
	}

	for i, layer := range s.Layers {
		errs = append(errs, layer.validate(at.Field("layers").Index(i)))
	}

	errs = append(errs, validateEnvMap(at.Field("env"), s.Env))

	return errors.Join(errs...)
}
