package envspec

import (
	"errors"
	"strings"
)

// DotfilesSpec configures cloning and installing a user dotfiles repository.
type DotfilesSpec struct {
	Repository     string `json:"repository" yaml:"repository" jsonschema:"minLength=1"`
	Ref            string `json:"ref,omitempty" yaml:"ref,omitempty"`
	TargetPath     string `json:"targetPath,omitempty" yaml:"targetPath,omitempty"`
	InstallCommand string `json:"installCommand,omitempty" yaml:"installCommand,omitempty"`
	SecretRef      string `json:"secretRef,omitempty" yaml:"secretRef,omitempty"`
}

func (d *DotfilesSpec) validate(at fieldPath) error {
	var errs []error
	if strings.TrimSpace(d.Repository) == "" {
		errs = append(errs, newFieldError(at.Field("repository"), RuleRequired, "must not be empty"))
	}
	if d.TargetPath != "" && hasTraversalSegment(d.TargetPath) {
		errs = append(errs, newFieldError(
			at.Field("targetPath"),
			RulePath,
			"%q must not contain '..' traversal",
			d.TargetPath,
		))
	}

	return errors.Join(errs...)
}
