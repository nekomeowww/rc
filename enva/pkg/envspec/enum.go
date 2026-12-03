package envspec

import (
	"slices"

	"github.com/invopop/jsonschema"
)

// enumSchema returns the JSON Schema of a string enumeration that accepts
// exactly values.
func enumSchema[T ~string](values []T) *jsonschema.Schema {
	enum := make([]any, len(values))
	for i, v := range values {
		enum[i] = string(v)
	}

	return &jsonschema.Schema{
		Type: "string",
		Enum: enum,
	}
}

// enumValid reports whether v is one of values.
func enumValid[T ~string](values []T, v T) bool {
	return slices.Contains(values, v)
}
