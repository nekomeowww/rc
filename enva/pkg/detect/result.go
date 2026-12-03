package detect

import (
	"fmt"
	"slices"
)

// Group is the kind of a Result. Results of one group are merged together.
type Group string

const (
	// GroupOverlay is an overlay built from repository files, such as a pixi
	// environment. Name is the overlay kind and Files holds its inputs.
	GroupOverlay Group = "overlay"
	// GroupToolManager is the tool manager the repository configures, such as
	// mise. Name is the tool manager.
	GroupToolManager Group = "toolManager"
	// GroupTool is a user-space tool and the version the repository asks for.
	GroupTool Group = "tool"
)

// Groups lists every Group in the order a Registry returns them.
var Groups = []Group{
	GroupOverlay,
	GroupToolManager,
	GroupTool,
}

// String returns the group name.
func (g Group) String() string {
	return string(g)
}

// Valid reports whether g is one of Groups.
func (g Group) Valid() bool {
	return slices.Contains(Groups, g)
}

func (g Group) order() int {
	return slices.Index(Groups, g)
}

// Result is one thing a Detector found.
type Result struct {
	// Detector is the name of the detector that found the result. The
	// Registry sets it.
	Detector string `json:"detector"`
	// Group is the kind of the result.
	Group Group `json:"group"`
	// Name is the tool, tool manager, or overlay kind, such as "node", "mise",
	// or "pixi".
	Name string `json:"name"`
	// Version is the version of a GroupTool result, such as "22" or "lts".
	Version string `json:"version,omitempty"`
	// Source is where the result came from, such as
	// "package.json > engines > node". For a tool at its detector's default
	// version, it names the file that revealed the toolchain.
	Source string `json:"source,omitempty"`
	// Files holds the inputs of a GroupOverlay result by relative path.
	Files map[string]string `json:"files,omitempty"`
	// LockFile names the lockfile among Files, if there is one.
	LockFile string `json:"lockFile,omitempty"`
}

func (r Result) validate() error {
	if !r.Group.Valid() {
		return fmt.Errorf("result %q has unknown group %q", r.Name, r.Group)
	}
	if r.Name == "" {
		return fmt.Errorf("%s result has an empty name", r.Group)
	}
	if r.Group == GroupTool && r.Version == "" {
		return fmt.Errorf("tool %q has an empty version", r.Name)
	}
	if r.LockFile != "" {
		if _, ok := r.Files[r.LockFile]; !ok {
			return fmt.Errorf("%s result %q names lockfile %q that is not among its files", r.Group, r.Name, r.LockFile)
		}
	}

	return nil
}

// Results is the ordered output of a Registry run.
type Results []Result

// FilterByGroup returns the results of group g, in order.
func (rs Results) FilterByGroup(g Group) Results {
	var out Results
	for _, r := range rs {
		if r.Group == g {
			out = append(out, r)
		}
	}

	return out
}
