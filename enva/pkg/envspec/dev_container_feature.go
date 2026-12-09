package envspec

import (
	"errors"
	"maps"
	"slices"
	"strings"
)

// DevContainerFeature references an OCI Dev Container Feature and its typed options.
type DevContainerFeature struct {
	Ref  string                 `json:"ref"            yaml:"ref"`
	With map[string]OptionValue `json:"with,omitempty" yaml:"with,omitempty"`
}

func (f DevContainerFeature) validate(at fieldPath) error {
	var errs []error
	if strings.TrimSpace(f.Ref) == "" {
		errs = append(errs, newFieldError(at.Field("ref"), RuleRequired, "must not be empty"))
	}

	with := at.Field("with")

	for _, k := range slices.Sorted(maps.Keys(f.With)) {
		if strings.TrimSpace(k) == "" {
			errs = append(errs, newFieldError(with, RuleRequired, "contains an empty option key"))
			continue
		}

		errs = append(errs, f.With[k].validate(with.Key(k)))
	}

	return errors.Join(errs...)
}
