package envspec

import (
	"fmt"
)

// FieldError reports one rule an EnvSpec field breaks.
//
// Validate joins every FieldError it finds with errors.Join; use errors.As or
// walk the joined errors to inspect them one by one.
type FieldError struct {
	// Path locates the field, such as overlays[0].mountPath or
	// runtime.env["FOO"].type.
	Path string
	// Rule names the rule the field breaks.
	Rule Rule
	// Msg describes the violation for a person.
	Msg string
}

// Error returns "path: msg".
func (e *FieldError) Error() string {
	if e.Path == "" {
		return e.Msg
	}

	return e.Path + ": " + e.Msg
}

func newFieldError(p fieldPath, rule Rule, format string, args ...any) *FieldError {
	return &FieldError{
		Path: p.String(),
		Rule: rule,
		Msg:  fmt.Sprintf(format, args...),
	}
}
