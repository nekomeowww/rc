// Package syspkg installs the system packages of an EnvSpec with the
// container OS package manager: one Installer per package manager, and the
// auto mode trying them in the order Installers lists them.
package syspkg

import (
	"fmt"
	"slices"
	"strings"

	"al.essio.dev/pkg/shellescape"

	"github.com/nekomeowww/rc/enva/pkg/builder/step"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
)

// stepName is the name of the step that installs the system packages.
const stepName = "install-packages"

// Installer installs packages with one OS package manager.
type Installer interface {
	// Manager returns the package manager the Installer uses.
	Manager() envspec.PackageManager
	// Command returns the executable whose presence shows the package
	// manager is installed.
	Command() string
	// InstallScript returns the shell script that installs packages, each
	// already quoted for the shell.
	InstallScript(packages []string) string
}

// Installers returns every Installer, in the order auto tries them.
func Installers() []Installer {
	return []Installer{
		apt{},
		apk{},
		dnf{},
		pacman{},
	}
}

// ComposeInstallStep returns the step that installs packages with manager, or with
// the first package manager of Installers found in the image when manager
// is auto or empty.
func ComposeInstallStep(manager envspec.PackageManager, packages []string) (step.Step, error) {
	quoted := make([]string, len(packages))
	for i, p := range packages {
		quoted[i] = shellescape.Quote(p)
	}

	s := step.Step{
		Name: stepName,
		Env:  map[string]string{},
	}
	if manager == "" || manager == envspec.PackageManagerAuto {
		s.Script = autoScript(Installers(), quoted)
		return s, nil
	}

	i := slices.IndexFunc(Installers(), func(in Installer) bool {
		return in.Manager() == manager
	})
	if i < 0 {
		return step.Step{}, fmt.Errorf("package manager %q is not supported", manager)
	}
	s.Script = Installers()[i].InstallScript(quoted)

	return s, nil
}

// autoScript returns a script that installs packages with the first
// installer whose command the image has.
func autoScript(installers []Installer, packages []string) string {
	var b strings.Builder
	for i, in := range installers {
		keyword := "if"
		if i > 0 {
			keyword = "elif"
		}
		fmt.Fprintf(&b, "%s command -v %s >/dev/null 2>&1; then %s; ", keyword, in.Command(), in.InstallScript(packages))
	}
	b.WriteString(`else echo "no supported package manager found" >&2; exit 1; fi`)

	return b.String()
}

// apt installs packages on Debian and Ubuntu.
type apt struct{}

func (apt) Manager() envspec.PackageManager {
	return envspec.PackageManagerAPT
}

func (apt) Command() string {
	return "apt-get"
}

func (apt) InstallScript(packages []string) string {
	return "export DEBIAN_FRONTEND=noninteractive && apt-get update && apt-get install -y --no-install-recommends " +
		strings.Join(packages, " ")
}

// apk installs packages on Alpine.
type apk struct{}

func (apk) Manager() envspec.PackageManager {
	return envspec.PackageManagerAPK
}

func (apk) Command() string {
	return "apk"
}

func (apk) InstallScript(packages []string) string {
	return "apk add --no-cache " + strings.Join(packages, " ")
}

// dnf installs packages on Fedora and RHEL.
type dnf struct{}

func (dnf) Manager() envspec.PackageManager {
	return envspec.PackageManagerDNF
}

func (dnf) Command() string {
	return "dnf"
}

func (dnf) InstallScript(packages []string) string {
	return "dnf install -y " + strings.Join(packages, " ") + " && dnf clean all"
}

// pacman installs packages on Arch Linux.
type pacman struct{}

func (pacman) Manager() envspec.PackageManager {
	return envspec.PackageManagerPacman
}

func (pacman) Command() string {
	return "pacman"
}

func (pacman) InstallScript(packages []string) string {
	return "pacman -Sy --noconfirm " + strings.Join(packages, " ")
}
