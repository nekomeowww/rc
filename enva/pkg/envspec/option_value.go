package envspec

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/invopop/jsonschema"
	"go.yaml.in/yaml/v4"
)

// OptionValue is a deterministic Dev Container Feature option restricted to string, bool, or int64.
// Floating-point numbers are explicitly rejected to guarantee canonical JCS serialization.
type OptionValue struct {
	kind    OptionKind
	strVal  string
	boolVal bool
	intVal  int64
}

// NewStringOption constructs a string OptionValue.
func NewStringOption(v string) OptionValue {
	return OptionValue{
		kind:   OptionKindString,
		strVal: v,
	}
}

// NewBoolOption constructs a boolean OptionValue.
func NewBoolOption(v bool) OptionValue {
	return OptionValue{
		kind:    OptionKindBool,
		boolVal: v,
	}
}

// NewInt64Option constructs an int64 OptionValue.
func NewInt64Option(v int64) OptionValue {
	return OptionValue{
		kind:   OptionKindInt64,
		intVal: v,
	}
}

// Kind returns the scalar kind of this option value.
func (o OptionValue) Kind() OptionKind {
	return o.kind
}

// IsZero reports whether the OptionValue is unset.
func (o OptionValue) IsZero() bool {
	return o.kind == ""
}

// StringVal returns the underlying string and true when Kind is OptionKindString.
func (o OptionValue) StringVal() (string, bool) {
	if o.kind != OptionKindString {
		return "", false
	}

	return o.strVal, true
}

// BoolVal returns the underlying bool and true when Kind is OptionKindBool.
func (o OptionValue) BoolVal() (bool, bool) {
	if o.kind != OptionKindBool {
		return false, false
	}

	return o.boolVal, true
}

// Int64Val returns the underlying int64 and true when Kind is OptionKindInt64.
func (o OptionValue) Int64Val() (int64, bool) {
	if o.kind != OptionKindInt64 {
		return 0, false
	}

	return o.intVal, true
}

// Any returns the underlying Go scalar (string, bool, or int64), or nil if unset.
func (o OptionValue) Any() any {
	switch o.kind {
	case OptionKindString:
		return o.strVal
	case OptionKindBool:
		return o.boolVal
	case OptionKindInt64:
		return o.intVal
	default:
		return nil
	}
}

// MarshalJSON encodes OptionValue as its underlying JSON scalar.
func (o OptionValue) MarshalJSON() ([]byte, error) {
	switch o.kind {
	case OptionKindString:
		out, err := json.Marshal(o.strVal)
		if err != nil {
			return nil, fmt.Errorf("marshal: %w", err)
		}

		return out, nil
	case OptionKindBool:
		out, err := json.Marshal(o.boolVal)
		if err != nil {
			return nil, fmt.Errorf("marshal: %w", err)
		}

		return out, nil
	case OptionKindInt64:
		out, err := json.Marshal(o.intVal)
		if err != nil {
			return nil, fmt.Errorf("marshal: %w", err)
		}

		return out, nil
	default:
		return nil, errors.New("option value has unset or unsupported kind")
	}
}

// UnmarshalJSON decodes a JSON scalar into OptionValue, rejecting floats, null, arrays, and objects.
func (o *OptionValue) UnmarshalJSON(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()

	var raw any

	err := dec.Decode(&raw)
	if err != nil {
		return fmt.Errorf("decode: %w", err)
	}

	opt, err := optionValueFromDecoded(raw)
	if err != nil {
		return err
	}

	*o = opt

	return nil
}

// MarshalYAML encodes OptionValue as its underlying YAML scalar.
func (o OptionValue) MarshalYAML() (any, error) {
	switch o.kind {
	case OptionKindString:
		return o.strVal, nil
	case OptionKindBool:
		return o.boolVal, nil
	case OptionKindInt64:
		return o.intVal, nil
	default:
		return nil, errors.New("option value has unset or unsupported kind")
	}
}

// UnmarshalYAML decodes a YAML scalar into OptionValue, rejecting floats, null, sequences, and mappings.
func (o *OptionValue) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind != yaml.ScalarNode {
		return errors.New("feature option must be a string, bool, or int64 scalar")
	}

	switch value.Tag {
	case "!!str":
		*o = NewStringOption(value.Value)
		return nil
	case "!!bool":
		var b bool

		err := value.Decode(&b)
		if err != nil {
			return fmt.Errorf("decode: %w", err)
		}

		*o = NewBoolOption(b)

		return nil
	case "!!int":
		var n int64

		err := value.Decode(&n)
		if err != nil {
			return fmt.Errorf("feature option integer out of int64 range: %w", err)
		}

		*o = NewInt64Option(n)

		return nil
	case "!!float":
		return fmt.Errorf("feature option %q is a float; only string, bool, or int64 are allowed", value.Value)
	default:
		return fmt.Errorf("feature option has unsupported YAML tag %q; only string, bool, or int64 are allowed", value.Tag)
	}
}

func optionValueFromDecoded(raw any) (OptionValue, error) {
	switch v := raw.(type) {
	case string:
		return NewStringOption(v), nil
	case bool:
		return NewBoolOption(v), nil
	case json.Number:
		s := v.String()
		if strings.ContainsAny(s, ".eE") {
			return OptionValue{}, fmt.Errorf(
				"feature option %q is a float; only string, bool, or int64 are allowed",
				s,
			)
		}

		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return OptionValue{}, fmt.Errorf("feature option %q is not a valid int64: %w", s, err)
		}

		return NewInt64Option(n), nil
	case int64:
		return NewInt64Option(v), nil
	case int:
		return NewInt64Option(int64(v)), nil
	default:
		return OptionValue{}, fmt.Errorf("feature option must be string, bool, or int64, got %T", raw)
	}
}

// JSONSchema returns the JSON Schema for OptionValue (string, boolean, or integer only).
func (OptionValue) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		OneOf: []*jsonschema.Schema{
			{
				Type: "string",
			},
			{
				Type: "boolean",
			},
			{
				Type: "integer",
			},
		},
	}
}

func (o OptionValue) validate(at fieldPath) error {
	if o.IsZero() {
		return newFieldError(at, RuleRequired, "must be a string, bool, or int64")
	}

	if !o.kind.Valid() {
		return newFieldError(at, RuleEnum, "has unsupported kind %q", o.kind)
	}

	return nil
}
