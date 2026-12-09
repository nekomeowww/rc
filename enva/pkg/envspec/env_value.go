package envspec

import (
	"errors"
	"maps"
	"slices"
)

// EnvValue unifies literal env vars and secret references with UI metadata.
// Label is UI-only and excluded from buildKey and contentHash.
type EnvValue struct {
	Type  EnvValueType `json:"type"            yaml:"type"`
	Label string       `json:"label,omitempty" yaml:"label,omitempty"`
	Value string       `json:"value"           jsonschema:"minLength=1" yaml:"value"`
}

func (v EnvValue) validate(at fieldPath) error {
	var errs []error
	if !v.Type.Valid() {
		errs = append(errs, enumError(at.Field("type"), envValueTypeValues, v.Type))
	}

	if v.Value == "" {
		errs = append(errs, newFieldError(at.Field("value"), RuleRequired, "must not be empty"))
	}

	return errors.Join(errs...)
}

// validateEnvMap checks the variable names of env and each of its values.
func validateEnvMap(at fieldPath, env map[string]EnvValue) error {
	var errs []error

	for _, k := range slices.Sorted(maps.Keys(env)) {
		if !isValidEnvKey(k) {
			errs = append(errs, newFieldError(at.Key(k), RuleFormat, "is not a valid environment variable name"))
			continue
		}

		errs = append(errs, env[k].validate(at.Key(k)))
	}

	return errors.Join(errs...)
}

func isValidEnvKey(key string) bool {
	if key == "" {
		return false
	}

	for i := range len(key) {
		c := key[i]
		isLetter := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_'
		isDigit := c >= '0' && c <= '9'

		if i == 0 && !isLetter {
			return false
		}

		if !isLetter && !isDigit {
			return false
		}
	}

	return true
}
