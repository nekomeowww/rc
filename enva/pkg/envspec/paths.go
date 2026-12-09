package envspec

import (
	"cmp"
	"errors"
	"fmt"
	"strings"

	"github.com/nekomeowww/rc/enva/pkg/fspath"
)

// ValidateInlineFilePath verifies that p is strictly under ~/* or /workspace/* with no path traversal.
func ValidateInlineFilePath(p string) error {
	if p == "" {
		return errors.New("path must not be empty")
	}

	var relStr string

	switch {
	case strings.HasPrefix(p, "~/"):
		relStr = strings.TrimPrefix(p, "~/")
	case strings.HasPrefix(p, DefaultWorkdir+"/"):
		relStr = strings.TrimPrefix(p, DefaultWorkdir+"/")
	default:
		return fmt.Errorf("path %q must be strictly under ~/ or %s/", p, DefaultWorkdir)
	}

	rel, err := fspath.NewRel(relStr)
	if err != nil || rel.IsZero() {
		return fmt.Errorf(
			"path %q must be a clean relative path under ~/ or %s/: %w",
			p,
			DefaultWorkdir,
			cmp.Or(err, fspath.ErrNotClean),
		)
	}

	return nil
}

// validateEnvPath checks that p is "~", "~/..." (clean relative), a clean
// absolute slash path, or a clean relative slash path.
func validateEnvPath(p string) error {
	if p == "~" {
		return nil
	}

	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		_, err := fspath.NewRel(rest)
		return err
	}

	if strings.HasPrefix(p, "/") {
		_, err := fspath.NewAbs(p)
		return err
	}

	_, err := fspath.NewRel(p)

	return err
}
