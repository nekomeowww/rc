package envspec

import (
	"encoding/json"
	"fmt"

	"github.com/invopop/jsonschema"
)

// GenerateJSONSchema generates the canonical Draft 2020-12 JSON Schema for EnvSpec v1,
// reflected directly from the Go types so schema and types stay in sync.
func GenerateJSONSchema() ([]byte, error) {
	r := &jsonschema.Reflector{
		BaseSchemaID:   jsonschema.ID("https://rc.example.com/schemas/envspec/v1"),
		ExpandedStruct: true,
	}
	schema := r.Reflect(&EnvSpec{})
	schema.Title = "EnvSpec v1"
	schema.Description = "Canonical single-container, deterministic filesystem and process-env recipe."

	out, err := json.MarshalIndent(schema, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal: %w", err)
	}

	return out, nil
}
