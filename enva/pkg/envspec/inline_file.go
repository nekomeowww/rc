package envspec

import (
	"errors"
	"strconv"
)

// InlineFile describes a non-sensitive configuration file materialized under ~/* or /workspace/*.
type InlineFile struct {
	Path      string `json:"path"                jsonschema:"minLength=3"          yaml:"path"`
	Content   string `json:"content"             yaml:"content"`
	Mode      string `json:"mode,omitempty"      jsonschema:"pattern=^[0-7]{3,4}$" yaml:"mode,omitempty"`
	Overwrite bool   `json:"overwrite,omitempty" yaml:"overwrite,omitempty"`
}

func (f InlineFile) validate(at fieldPath) error {
	var errs []error

	err := ValidateInlineFilePath(f.Path)
	if err != nil {
		errs = append(errs, newFieldError(at.Field("path"), RulePath, "%v", err))
	}

	if f.Mode != "" {
		err := validateFileMode(f.Mode)
		if err != nil {
			errs = append(errs, newFieldError(at.Field("mode"), RuleFormat, "%v", err))
		}
	}

	return errors.Join(errs...)
}

func validateFileMode(mode string) error {
	if len(mode) < 3 || len(mode) > 4 {
		return errors.New("mode " + strconv.Quote(mode) + " must be a 3- or 4-digit octal string")
	}

	parsed, err := strconv.ParseUint(mode, 8, 32)
	if err != nil || parsed > 0o7777 {
		return errors.New("mode " + strconv.Quote(mode) + " is not a valid octal file mode")
	}

	return nil
}
