package envspec

import (
	"strings"
)

// Omission is something NewFromDetection found but left out of the EnvSpec
// it returned.
type Omission struct {
	// Field locates what was left out, such as
	// overlays[0].files["pixi.lock"] or userSpace.tools["godot"].
	Field string
	// Reason explains, for a person, why it was left out.
	Reason string
	// Digest is "sha256:<hex>" of a file left out, and empty otherwise.
	Digest string
}

// IncompleteError reports what NewFromDetection left out of an EnvSpec it
// could not express in full. The EnvSpec returned with it is valid and
// usable; the caller can warn with the omissions and build it.
//
// TODO: carry overlay inputs by path and digest instead of inline, so a
// lockfile of any size and a pixi manifest in pyproject.toml stay in the
// EnvSpec, and install tools from repository plugins in the project's own
// environment. The project planning slice of the shared environment design
// adds both.
type IncompleteError struct {
	Omissions []Omission
}

// Error lists the omissions.
func (e *IncompleteError) Error() string {
	msgs := make([]string, 0, len(e.Omissions))

	for _, o := range e.Omissions {
		msg := o.Field + " left out: " + o.Reason
		if o.Digest != "" {
			msg += " (" + o.Digest + ")"
		}

		msgs = append(msgs, msg)
	}

	return strings.Join(msgs, "; ")
}
