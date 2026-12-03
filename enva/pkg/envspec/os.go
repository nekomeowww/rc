package envspec

import (
	"github.com/invopop/jsonschema"
)

// OS is the operating system an EnvSpec targets, named as GOOS and the OCI
// image config name it.
//
// NOTICE: Go keeps its list of GOOS values in internal/syslist, which cannot
// be imported, and the OCI image spec defines no constants for them, so the
// values EnvSpec v1 accepts are listed here.
// Reference: https://github.com/golang/go/blob/go1.26.0/src/internal/syslist/syslist.go
type OS string

const (
	// OSLinux targets Linux containers.
	OSLinux OS = "linux"
	// OSWindows targets Windows containers.
	OSWindows OS = "windows"
	// OSDarwin targets macOS hosts.
	OSDarwin OS = "darwin"
)

var osValues = []OS{
	OSLinux,
	OSWindows,
	OSDarwin,
}

// String returns the OS name.
func (o OS) String() string {
	return string(o)
}

// Valid reports whether o is an OS EnvSpec v1 accepts.
func (o OS) Valid() bool {
	return enumValid(osValues, o)
}

// JSONSchema returns the JSON Schema of OS.
func (OS) JSONSchema() *jsonschema.Schema {
	return enumSchema(osValues)
}
