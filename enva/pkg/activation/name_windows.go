package activation

import (
	"strings"
)

// sameName reports whether two variable names name the same variable;
// Windows compares them case-insensitively.
func sameName(a, b string) bool {
	return strings.EqualFold(a, b)
}
