package builder

import "slices"

// ApplyPart selects the part of an EnvSpec that Apply replays. The zero
// value replays every part.
type ApplyPart string

const (
	// ApplyPartSystem replays only system, which needs root.
	ApplyPartSystem ApplyPart = "system"
	// ApplyPartUser replays everything but system: the userSpace files and
	// setup steps, and the overlays. It needs no root.
	ApplyPartUser ApplyPart = "user"
)

var applyPartValues = []ApplyPart{
	ApplyPartSystem,
	ApplyPartUser,
}

// Valid reports whether p is a known part.
func (p ApplyPart) Valid() bool {
	return slices.Contains(applyPartValues, p)
}

// includes reports whether replaying p replays part, the zero value
// replaying every part.
func (p ApplyPart) includes(part ApplyPart) bool {
	return p == "" || p == part
}
