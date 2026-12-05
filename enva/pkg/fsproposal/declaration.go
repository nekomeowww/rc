package fsproposal

import (
	"fmt"

	"github.com/nekomeowww/rc/enva/pkg/detect"
)

// Declaration is what the proposal declared from a detection result: an
// overlay built from its manifest, a tool manager, or a tool at a version.
type Declaration struct {
	Group detect.Group `json:"group"`
	// Name is the overlay name, the tool manager, or the tool.
	Name string `json:"name"`
	// Kind is the overlay kind, such as pixi, for an overlay.
	Kind string `json:"kind,omitempty"`
	// Version is the version of a tool.
	Version string `json:"version,omitempty"`
	// Dir is the absolute directory whose files the detection read.
	Dir string `json:"dir"`
	// Source names the file, and the field in it, that the declaration
	// comes from, such as "package.json > engines > node".
	Source string `json:"source,omitempty"`
}

// String describes d for a review, such as "pixi overlay proj" or
// "tool node 22".
func (d Declaration) String() string {
	switch d.Group {
	case detect.GroupOverlay:
		return fmt.Sprintf("%s overlay %s", d.Kind, d.Name)
	case detect.GroupToolManager:
		return "tool manager " + d.Name
	default:
		return fmt.Sprintf("tool %s %s", d.Name, d.Version)
	}
}
