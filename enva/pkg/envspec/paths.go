package envspec

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
)

// ValidateInlineFilePath verifies that p is strictly under ~/* or /workspace/* with no path traversal.
func ValidateInlineFilePath(p string) error {
	if p == "" {
		return errors.New("path must not be empty")
	}
	if strings.ContainsRune(p, '\x00') || strings.ContainsRune(p, '\\') {
		return fmt.Errorf("path %q contains forbidden characters", p)
	}

	var rel string
	switch {
	case strings.HasPrefix(p, "~/"):
		rel = strings.TrimPrefix(p, "~/")
	case strings.HasPrefix(p, "/workspace/"):
		rel = strings.TrimPrefix(p, "/workspace/")
	default:
		return fmt.Errorf("path %q must be strictly under ~/ or /workspace/", p)
	}

	if rel == "" || strings.HasPrefix(rel, "/") || strings.HasSuffix(rel, "/") {
		return fmt.Errorf("path %q must target a file under ~/ or /workspace/", p)
	}

	for seg := range strings.SplitSeq(rel, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("path %q contains invalid or traversal segment %q", p, seg)
		}
	}

	if cleaned := path.Clean(rel); cleaned != rel || strings.HasPrefix(cleaned, "..") {
		return fmt.Errorf("path %q is not a clean relative path under ~/ or /workspace/", p)
	}
	return nil
}

// checkAbsoluteNoTraversal reports why p is not an absolute path free of
// forbidden characters and '..' segments, or nil when it is.
func checkAbsoluteNoTraversal(p string) error {
	if !strings.HasPrefix(p, "/") {
		return fmt.Errorf("%q must be an absolute path", p)
	}
	if strings.ContainsRune(p, '\x00') || strings.ContainsRune(p, '\\') {
		return fmt.Errorf("%q contains forbidden characters", p)
	}
	if hasTraversalSegment(p) {
		return fmt.Errorf("%q must not contain '..' traversal", p)
	}
	return nil
}

func hasTraversalSegment(p string) bool {
	return slices.Contains(strings.Split(p, "/"), "..")
}
