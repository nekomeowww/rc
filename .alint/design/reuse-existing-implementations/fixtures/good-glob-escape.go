package fixtures

import "strings"

// HasGlob reports whether a selector pattern has an unescaped glob
// character. A backslash escapes the next character, so `team\-c` and
// `a\*b` are literal names. Controllers that index patterns call it.
func HasGlob(pattern string) bool {
	escaped := false

	for _, r := range pattern {
		switch {
		case escaped:
			escaped = false
		case r == '\\':
			escaped = true
		case strings.ContainsRune("*?[", r):
			return true
		}
	}

	return false
}
