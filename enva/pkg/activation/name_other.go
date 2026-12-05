//go:build !windows

package activation

// sameName reports whether two variable names name the same variable.
func sameName(a, b string) bool {
	return a == b
}
