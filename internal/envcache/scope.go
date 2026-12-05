package envcache

import (
	"errors"
	"fmt"
	"path"

	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/plan"
)

// installerName returns the installer of units of kind, which the key
// names with its version: mise for plan.UnitKindTool, and the tool of the
// kind's name, such as pixi, otherwise.
func installerName(kind plan.UnitKind) string {
	if kind == plan.UnitKindTool {
		return envspec.ToolManagerMise.String()
	}

	return kind.String()
}

// Scope is what the keys of a plan depend on besides its units: the
// repository and checkout the plan was computed from, the platform the
// units install for, and the installer versions.
type Scope struct {
	// Repository identifies the repository: its remote as plan.ReadRemote
	// normalizes it, or, for a repository without a remote, an ID no other
	// repository has, such as its Kubernetes UID, so its artifacts are not
	// shared.
	Repository string
	// Checkout is the absolute path Workspaces mount the checkout at, such
	// as "/workspace/app". It keys the units that record it.
	Checkout string
	// Platform is the platform the units install for.
	Platform envspec.PlatformSpec
	// Installers maps each unit kind to the version of the installer that
	// installs its units: mise for plan.UnitKindTool, and pixi, uv, or
	// pnpm for the kind of that name. A pnpm tool unit a project requires
	// is keyed on its own and replaces the pnpm installer.
	Installers map[plan.UnitKind]string
}

// validate reports whether s can key units.
func (s Scope) validate(units []plan.Unit) error {
	var errs []error
	if s.Repository == "" {
		errs = append(errs, errors.New("scope has no repository"))
	}
	if !path.IsAbs(s.Checkout) {
		errs = append(errs, fmt.Errorf("scope has checkout path %q, which is not absolute", s.Checkout))
	}
	if !s.Platform.OS.Valid() || !s.Platform.Arch.Valid() {
		errs = append(errs, fmt.Errorf("scope has unknown platform %s/%s", s.Platform.OS, s.Platform.Arch))
	}
	missing := make(map[plan.UnitKind]bool)
	for _, u := range units {
		if s.Installers[u.Kind] == "" && !missing[u.Kind] {
			missing[u.Kind] = true
			errs = append(errs, fmt.Errorf("scope has no version of installer %q for %s units", installerName(u.Kind), u.Kind))
		}
	}

	return errors.Join(errs...)
}
