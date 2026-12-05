package fsproposal

// Entry is one reviewable line of a Proposal: a file the edit session
// changed and what the proposal did with it.
type Entry struct {
	// Path is the inline file path of the file (~/... or /workspace/...)
	// when it has one, the absolute path otherwise.
	Path string `json:"path"`
	// Kind is how the session changed the file.
	Kind ChangeKind `json:"kind"`
	// Reason is why the entry is kept or left out.
	Reason Reason `json:"reason"`
	// Declaration names the declaration the file feeds, such as
	// "pixi overlay proj" or "tool node 22", when it feeds one.
	Declaration string `json:"declaration,omitempty"`
}

// Kept reports whether the entry is part of the proposed EnvSpec.
func (e Entry) Kept() bool {
	return e.Reason.Kept()
}
