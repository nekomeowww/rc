package fixtures

import "strings"

// alint-expect: private copy of HasGlob that lost the backslash escape, so an escaped pattern such as `a\*b` counts as a glob
// hasGlob reports whether a selector pattern has a glob character.
func hasGlob(pattern string) bool {
	return strings.ContainsAny(pattern, "*?[")
}

// selectsByName reports whether pattern selects name without a glob match.
func selectsByName(pattern, name string) bool {
	if hasGlob(pattern) {
		return false
	}

	return pattern == name
}
