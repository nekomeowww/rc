package envspec

import (
	"github.com/invopop/jsonschema"
)

// EnvValueType distinguishes literal environment values from secret references.
type EnvValueType string

const (
	// EnvValueTypeLiteral stores an inline non-sensitive string value.
	EnvValueTypeLiteral EnvValueType = "literal"
	// EnvValueTypeSecret stores a secret reference identifier (never plaintext secret bytes).
	EnvValueTypeSecret EnvValueType = "secret"
)

var envValueTypeValues = []EnvValueType{
	EnvValueTypeLiteral,
	EnvValueTypeSecret,
}

// String returns the env value type name.
func (t EnvValueType) String() string {
	return string(t)
}

// Valid reports whether t is an env value type EnvSpec v1 accepts.
func (t EnvValueType) Valid() bool {
	return enumValid(envValueTypeValues, t)
}

// JSONSchema returns the JSON Schema of EnvValueType.
func (EnvValueType) JSONSchema() *jsonschema.Schema {
	return enumSchema(envValueTypeValues)
}
