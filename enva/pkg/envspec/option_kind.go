package envspec

import (
	"github.com/invopop/jsonschema"
)

// OptionKind identifies the concrete scalar type stored inside an OptionValue.
type OptionKind string

const (
	// OptionKindString indicates a string option value.
	OptionKindString OptionKind = "string"
	// OptionKindBool indicates a boolean option value.
	OptionKindBool OptionKind = "bool"
	// OptionKindInt64 indicates a 64-bit signed integer option value.
	OptionKindInt64 OptionKind = "int64"
)

var optionKindValues = []OptionKind{
	OptionKindString,
	OptionKindBool,
	OptionKindInt64,
}

// String returns the option kind name.
func (k OptionKind) String() string {
	return string(k)
}

// Valid reports whether k is an option kind an OptionValue may hold.
func (k OptionKind) Valid() bool {
	return enumValid(optionKindValues, k)
}

// JSONSchema returns the JSON Schema of OptionKind.
func (OptionKind) JSONSchema() *jsonschema.Schema {
	return enumSchema(optionKindValues)
}
