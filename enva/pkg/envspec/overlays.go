package envspec

import (
	"errors"

	"github.com/nekomeowww/rc/enva/pkg/fspath"
	"golang.org/x/exp/collection/set"
)

// validateOverlays checks every overlay and then the rules between them:
// names are unique and mount paths do not nest.
func validateOverlays(at fieldPath, overlays []OverlayRef) error {
	var errs []error

	seen := make(set.Set[string], len(overlays))

	for i, ov := range overlays {
		errs = append(errs, ov.validate(at.Index(i)))

		if ov.Name == "" {
			continue
		}

		if seen.Contains(ov.Name) {
			errs = append(errs, newFieldError(at.Index(i).Field("name"), RuleUnique, "%q is duplicated", ov.Name))
		}

		seen.Insert(ov.Name)
	}

	err := errors.Join(errs...)
	if err != nil {
		// The mount paths of overlays with an invalid name or mount path are
		// not meaningful, so nesting is checked only between valid overlays.
		return err
	}

	return validateOverlayMountPathsDisjoint(at, overlays)
}

// validateOverlayMountPathsDisjoint rejects overlays mounted at or inside
// another overlay's mount path.
func validateOverlayMountPathsDisjoint(at fieldPath, overlays []OverlayRef) error {
	paths := make([]fspath.Abs, len(overlays))
	for i, ov := range overlays {
		paths[i] = fspath.MustNewAbs(ov.MountPathOrDefault())
	}

	var errs []error

	for i := range paths {
		for j := range paths {
			if i != j && paths[i].Contains(paths[j]) {
				errs = append(errs, newFieldError(
					at.Index(j).Field("mountPath"),
					RuleDisjoint,
					"%q is inside %s %q; overlays cannot nest",
					paths[j],
					at.Index(i).Field("mountPath"),
					paths[i],
				))
			}
		}
	}

	return errors.Join(errs...)
}
