package envspec

import (
	"errors"
	"maps"
	"slices"
	"strings"
)

// UserSpec describes mutable user-space tools, dotfiles, inline files, and lifecycle scripts.
type UserSpec struct {
	ToolManager ToolManager       `json:"toolManager,omitempty" yaml:"toolManager,omitempty"`
	Tools       map[string]string `json:"tools,omitempty"       yaml:"tools,omitempty"`
	Dotfiles    *DotfilesSpec     `json:"dotfiles,omitempty"    yaml:"dotfiles,omitempty"`
	Files       []InlineFile      `json:"files,omitempty"       yaml:"files,omitempty"`
	Setup       []LifecycleStep   `json:"setup,omitempty"       yaml:"setup,omitempty"`
	Maintenance []LifecycleStep   `json:"maintenance,omitempty" yaml:"maintenance,omitempty"`
}

func (u *UserSpec) validate(at fieldPath) error {
	var errs []error
	if u.ToolManager != "" && !u.ToolManager.Valid() {
		errs = append(errs, enumError(at.Field("toolManager"), toolManagerValues, u.ToolManager))
	}

	tools := at.Field("tools")

	for _, name := range slices.Sorted(maps.Keys(u.Tools)) {
		if strings.TrimSpace(name) == "" {
			errs = append(errs, newFieldError(tools, RuleRequired, "contains an empty tool name"))
			continue
		}

		if strings.TrimSpace(u.Tools[name]) == "" {
			errs = append(errs, newFieldError(tools.Key(name), RuleRequired, "version must not be empty"))
		}
	}

	if u.Dotfiles != nil {
		errs = append(errs, u.Dotfiles.validate(at.Field("dotfiles")))
	}

	for i, f := range u.Files {
		errs = append(errs, f.validate(at.Field("files").Index(i)))
	}

	for i, step := range u.Setup {
		errs = append(errs, step.validate(at.Field("setup").Index(i)))
	}

	for i, step := range u.Maintenance {
		errs = append(errs, step.validate(at.Field("maintenance").Index(i)))
	}

	return errors.Join(errs...)
}
