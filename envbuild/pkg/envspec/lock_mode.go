package envspec

import (
	"github.com/invopop/jsonschema"
)

// LockMode controls whether floating tags/locks may resolve to newer digests or must stay frozen.
type LockMode string

const (
	// LockModeFloating allows floating refs to resolve to their current digests.
	LockModeFloating LockMode = "floating"
	// LockModeFrozen requires pinned digests and lockfiles for reproducible execution.
	LockModeFrozen LockMode = "frozen"
)

var lockModeValues = []LockMode{
	LockModeFloating,
	LockModeFrozen,
}

// String returns the lock mode name.
func (m LockMode) String() string {
	return string(m)
}

// Valid reports whether m is a known lock mode.
func (m LockMode) Valid() bool {
	return enumValid(lockModeValues, m)
}

// JSONSchema returns the JSON Schema of LockMode.
func (LockMode) JSONSchema() *jsonschema.Schema {
	return enumSchema(lockModeValues)
}
