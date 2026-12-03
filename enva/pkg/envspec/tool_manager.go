package envspec

import (
	"github.com/invopop/jsonschema"
)

// ToolManager is the tool that installs UserSpec tools.
type ToolManager string

const (
	// ToolManagerAuto defaults to mise when installing user-space tools.
	ToolManagerAuto ToolManager = "auto"
	// ToolManagerMise installs user-space tools via mise.
	ToolManagerMise ToolManager = "mise"
	// ToolManagerProto installs user-space tools via proto.
	ToolManagerProto ToolManager = "proto"
)

var toolManagerValues = []ToolManager{
	ToolManagerAuto,
	ToolManagerMise,
	ToolManagerProto,
}

// String returns the tool manager name.
func (m ToolManager) String() string {
	return string(m)
}

// Valid reports whether m is a tool manager EnvSpec v1 accepts.
func (m ToolManager) Valid() bool {
	return enumValid(toolManagerValues, m)
}

// JSONSchema returns the JSON Schema of ToolManager.
func (ToolManager) JSONSchema() *jsonschema.Schema {
	return enumSchema(toolManagerValues)
}
