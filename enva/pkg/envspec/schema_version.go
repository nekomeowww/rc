package envspec

import (
	"github.com/invopop/jsonschema"
)

// SchemaVersion identifies the EnvSpec schema a document is written against.
type SchemaVersion string

const (
	// SchemaVersionV1 is the canonical schema version identifier for EnvSpec v1.
	SchemaVersionV1 SchemaVersion = "envspec/v1"
)

var schemaVersionValues = []SchemaVersion{
	SchemaVersionV1,
}

// String returns the schema version identifier.
func (v SchemaVersion) String() string {
	return string(v)
}

// Valid reports whether v is a schema version this package understands.
func (v SchemaVersion) Valid() bool {
	return enumValid(schemaVersionValues, v)
}

// JSONSchema returns the JSON Schema of SchemaVersion.
func (SchemaVersion) JSONSchema() *jsonschema.Schema {
	return enumSchema(schemaVersionValues)
}
