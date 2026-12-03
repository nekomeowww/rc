package envspec

import (
	"github.com/invopop/jsonschema"
)

// Arch is the CPU architecture an EnvSpec targets, named as GOARCH and the
// OCI image config name it.
//
// NOTICE: Go keeps its list of GOARCH values in internal/syslist, which
// cannot be imported, and the OCI image spec defines no constants for them,
// so the values EnvSpec v1 accepts are listed here.
// Reference: https://github.com/golang/go/blob/go1.26.0/src/internal/syslist/syslist.go
type Arch string

const (
	// ArchAMD64 targets x86_64 CPUs.
	ArchAMD64 Arch = "amd64"
	// ArchARM64 targets 64-bit ARM CPUs.
	ArchARM64 Arch = "arm64"
)

var archValues = []Arch{
	ArchAMD64,
	ArchARM64,
}

// String returns the architecture name.
func (a Arch) String() string {
	return string(a)
}

// Valid reports whether a is an architecture EnvSpec v1 accepts.
func (a Arch) Valid() bool {
	return enumValid(archValues, a)
}

// JSONSchema returns the JSON Schema of Arch.
func (Arch) JSONSchema() *jsonschema.Schema {
	return enumSchema(archValues)
}
