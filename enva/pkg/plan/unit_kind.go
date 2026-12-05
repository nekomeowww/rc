package plan

import (
	"slices"
)

// UnitKind is what a Unit installs and the tool that installs it.
type UnitKind string

const (
	// UnitKindTool is a toolchain, such as node@22, that mise installs.
	UnitKindTool UnitKind = "tool"
	// UnitKindPixi is a pixi environment of a project.
	UnitKindPixi UnitKind = "pixi"
	// UnitKindUV is the virtual environment uv syncs for a project.
	UnitKindUV UnitKind = "uv"
	// UnitKindPNPM is the pnpm store that holds a project's packages.
	UnitKindPNPM UnitKind = "pnpm"
)

var unitKinds = []UnitKind{
	UnitKindTool,
	UnitKindPixi,
	UnitKindUV,
	UnitKindPNPM,
}

// String returns the kind name.
func (k UnitKind) String() string {
	return string(k)
}

// Valid reports whether k is one of the kinds a plan holds.
func (k UnitKind) Valid() bool {
	return slices.Contains(unitKinds, k)
}

// Layer returns the layer of the shared environment cache a unit of kind k
// belongs to: 2 for toolchains, which projects share, and 3 for project
// environments, which belong to one project.
// Reference: docs/ai/references/envspec/2026-12-05-shared-environment-cache-design.md, section 1.
func (k UnitKind) Layer() int {
	if k == UnitKindTool {
		return 2
	}

	return 3
}
