package plan

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/nekomeowww/rc/enva/pkg/fspath"
)

// digestPattern matches an input digest, a SHA-256 in the OCI digest form.
var digestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// Unit is one thing a repository's projects install: a toolchain, or the
// environment of one project. Its fields are what a cache key for its
// artifact is computed from, together with what the caller knows, such as
// the checkout path and the installer versions.
type Unit struct {
	// Kind is what the unit installs.
	Kind UnitKind `json:"kind"`
	// Dir is the slash-separated directory, relative to the repository
	// root, of the project the unit belongs to. Empty means the root.
	Dir string `json:"dir,omitempty"`
	// Name is the tool of a UnitKindTool unit, such as "node", or the
	// environment of a UnitKindPixi unit, such as "default".
	Name string `json:"name,omitempty"`
	// Version is the version of a UnitKindTool unit as the repository asks
	// for it, such as "22" or "1.98.1". It is empty for a tool whose version
	// mise resolves from the project's configuration.
	//
	// TODO: resolve a version that names a range or an alias, such as "22"
	// or "lts", to the exact version before computing a key, so a new
	// release builds a new artifact; until then such a key keeps the first
	// release it was built with. rc-kube env plan can resolve it with
	// `mise latest`, which needs the network.
	Version string `json:"version,omitempty"`
	// Inputs maps the files the install reads, by slash-separated path
	// relative to Dir, to their SHA-256 digest, such as
	// "sha256:9f86d0...". A change to any of them installs something else.
	Inputs map[string]string `json:"inputs,omitempty"`
	// LockFile names the lockfile among Inputs. Empty means the unit has
	// none and resolves when it installs, so two installs of the same
	// inputs can differ.
	LockFile string `json:"lockFile,omitempty"`
	// Requires lists, by ID, the UnitKindTool units the install runs with,
	// such as node and pnpm for a pnpm store, from Dir or the nearest
	// directory above it that has them.
	Requires []string `json:"requires,omitempty"`
	// ProjectScoped reports a UnitKindTool unit whose install runs code
	// from the repository, such as a mise plugin or template, so its
	// artifact belongs to the project rather than being shared by every
	// project that asks for the tool. Other kinds always belong to their
	// project.
	ProjectScoped bool `json:"projectScoped,omitempty"`
	// NeedsSource reports that the install reads more of the project than
	// Inputs, such as the project itself installed as an editable package,
	// workspace members, or lifecycle scripts, so it runs against the
	// checkout.
	NeedsSource bool `json:"needsSource,omitempty"`
	// PathDependent reports that what the unit installs records the
	// checkout path, such as an editable install or a pixi environment
	// named after its manifest path, so it is only valid at the path it was
	// installed against.
	PathDependent bool `json:"pathDependent,omitempty"`
}

// ID returns the unit's identity within a plan, such as ".:tool/node",
// "crates/a:pixi/cuda", or "web:pnpm".
func (u Unit) ID() string {
	dir := u.Dir
	if dir == "" {
		dir = "."
	}

	id := dir + ":" + u.Kind.String()
	if u.Name != "" {
		id += "/" + u.Name
	}

	return id
}

// Tool returns the tool of a UnitKindTool unit without the mise backend
// its name may carry, such as "pnpm" for "npm:pnpm".
func (u Unit) Tool() string {
	if _, tool, ok := strings.Cut(u.Name, ":"); ok {
		return tool
	}

	return u.Name
}

// Validate reports whether u is well formed.
func (u Unit) Validate() error {
	if !u.Kind.Valid() {
		return fmt.Errorf("unit %s has unknown kind %q", u.ID(), u.Kind)
	}

	if u.Dir != "" {
		_, err := fspath.NewRel(u.Dir)
		if err != nil {
			return fmt.Errorf("unit %s has directory %q outside the repository: %w", u.ID(), u.Dir, err)
		}
	}

	if u.Kind == UnitKindTool && u.Name == "" {
		return errors.New("unit " + u.ID() + " has no name")
	}

	if u.Kind == UnitKindTool && u.Version == "" && !u.ProjectScoped {
		return errors.New("unit " + u.ID() + " has no version and is not scoped to its project")
	}

	var errs []error

	for _, name := range slices.Sorted(maps.Keys(u.Inputs)) {
		rel, err := fspath.NewRel(name)
		if err != nil || rel.IsZero() {
			errs = append(errs, fmt.Errorf("unit %s has input %q outside its directory", u.ID(), name))
		}

		if !digestPattern.MatchString(u.Inputs[name]) {
			errs = append(errs, fmt.Errorf("unit %s has input %q with digest %q, not sha256:<hex>",
				u.ID(), name, u.Inputs[name]))
		}
	}

	if u.LockFile != "" {
		if _, ok := u.Inputs[u.LockFile]; !ok {
			errs = append(errs, fmt.Errorf("unit %s names lockfile %q that is not among its inputs", u.ID(), u.LockFile))
		}
	}

	return errors.Join(errs...)
}
