package envspec

import (
	"slices"
	"strings"

	"github.com/invopop/jsonschema"
	"github.com/samber/lo"
)

// enumSchema returns the JSON Schema of a string enumeration that accepts
// exactly values.
func enumSchema[T ~string](values []T) *jsonschema.Schema {
	return &jsonschema.Schema{
		Type: "string",
		Enum: lo.Map(values, func(v T, _ int) any { return string(v) }),
	}
}

// enumValid reports whether v is one of values.
func enumValid[T ~string](values []T, v T) bool {
	return slices.Contains(values, v)
}

// enumList renders values for a validation message, such as "linux, windows, darwin".
func enumList[T ~string](values []T) string {
	parts := make([]string, len(values))
	for i, v := range values {
		parts[i] = string(v)
	}

	return strings.Join(parts, ", ")
}

// enumError reports that the field at holds v, which is not one of values.
func enumError[T ~string](at fieldPath, values []T, v T) *FieldError {
	return newFieldError(at, RuleEnum, "%q is invalid: must be one of %s", v, enumList(values))
}
