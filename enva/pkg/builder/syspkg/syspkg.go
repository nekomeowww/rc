// Package syspkg installs the system packages of an EnvSpec with the
// container OS package manager: one installer per package manager, and the
// auto mode trying them in the order installers lists them.
package syspkg

import (
	"fmt"
	"strings"

	"al.essio.dev/pkg/shellescape"
	"github.com/samber/lo"

	"github.com/nekomeowww/rc/enva/pkg/builder/step"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
)

// stepName is the name of the step that installs the system packages.
const stepName = "install-packages"

// installer installs packages with one OS package manager.
type installer struct {
	manager envspec.PackageManager
	// command is the executable whose presence shows the package manager
	// is installed.
	command string
	// script installs the packages, already quoted for the shell, that
	// replace its %s.
	script string
}

// installers lists every package manager, in the order auto mode tries
// them.
var installers = []installer{
	// Debian and Ubuntu.
	{
		manager: envspec.PackageManagerAPT,
		command: "apt-get",
		script:  "export DEBIAN_FRONTEND=noninteractive && apt-get update && apt-get install -y --no-install-recommends %s",
	},
	// Alpine.
	{
		manager: envspec.PackageManagerAPK,
		command: "apk",
		script:  "apk add --no-cache %s",
	},
	// Fedora and RHEL.
	{
		manager: envspec.PackageManagerDNF,
		command: "dnf",
		script:  "dnf install -y %s && dnf clean all",
	},
	// Arch Linux.
	{
		manager: envspec.PackageManagerPacman,
		command: "pacman",
		script:  "pacman -Sy --noconfirm %s",
	},
}

// ComposeInstallStep returns the step that installs packages with manager,
// or with the first package manager found in the image when manager is
// auto or empty. It fails for a package manager it has no installer for.
func ComposeInstallStep(manager envspec.PackageManager, packages []string) (step.Step, error) {
	quoted := shellescape.QuoteCommand(packages)

	if manager == "" || manager == envspec.PackageManagerAuto {
		// if command -v <first> ...; then <install>; elif command -v <next> ...
		var script strings.Builder

		for i, in := range installers {
			keyword := lo.Ternary(i == 0, "if", "elif")
			install := fmt.Sprintf(in.script, quoted)
			fmt.Fprintf(&script, "%s command -v %s >/dev/null 2>&1; then %s; ", keyword, in.command, install)
		}

		script.WriteString(`else echo "no supported package manager found" >&2; exit 1; fi`)

		return step.Step{
			Name:   stepName,
			Script: script.String(),
		}, nil
	}

	in, ok := lo.Find(installers, func(in installer) bool {
		return in.manager == manager
	})
	if !ok {
		return step.Step{}, fmt.Errorf("package manager %q is not supported", manager)
	}

	return step.Step{
		Name:   stepName,
		Script: fmt.Sprintf(in.script, quoted),
	}, nil
}
