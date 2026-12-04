package envspec

import (
	"github.com/invopop/jsonschema"
)

// PackageManager is the container OS package manager that installs
// SystemSpec packages.
type PackageManager string

const (
	// PackageManagerAuto auto-detects the container OS package manager.
	PackageManagerAuto PackageManager = "auto"
	// PackageManagerAPT installs packages with apt-get.
	PackageManagerAPT PackageManager = "apt"
	// PackageManagerAPK installs packages with apk.
	PackageManagerAPK PackageManager = "apk"
	// PackageManagerDNF installs packages with dnf.
	PackageManagerDNF PackageManager = "dnf"
	// PackageManagerPacman installs packages with pacman.
	PackageManagerPacman PackageManager = "pacman"
)

var packageManagerValues = []PackageManager{
	PackageManagerAuto,
	PackageManagerAPT,
	PackageManagerAPK,
	PackageManagerDNF,
	PackageManagerPacman,
}

// String returns the package manager name.
func (m PackageManager) String() string {
	return string(m)
}

// Valid reports whether m is a package manager EnvSpec v1 accepts.
func (m PackageManager) Valid() bool {
	return enumValid(packageManagerValues, m)
}

// JSONSchema returns the JSON Schema of PackageManager.
func (PackageManager) JSONSchema() *jsonschema.Schema {
	return enumSchema(packageManagerValues)
}

// OS returns the OS whose packages m installs, the auto mode included,
// or "" for an unknown package manager. Every package manager EnvSpec v1
// accepts is a Linux one.
func (m PackageManager) OS() OS {
	if m == "" || m.Valid() {
		return OSLinux
	}

	return ""
}
