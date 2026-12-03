package envspec

import (
	"errors"
	"strings"
	"time"
)

// LifecycleStep describes an initialization or maintenance shell step.
type LifecycleStep struct {
	Name    string              `json:"name,omitempty" yaml:"name,omitempty"`
	Workdir string              `json:"workdir,omitempty" yaml:"workdir,omitempty"`
	Timeout string              `json:"timeout,omitempty" yaml:"timeout,omitempty"`
	Env     map[string]EnvValue `json:"env,omitempty" yaml:"env,omitempty"`
	Run     string              `json:"run" yaml:"run"`
}

func (s LifecycleStep) validate(at fieldPath) error {
	var errs []error
	if strings.TrimSpace(s.Run) == "" {
		errs = append(errs, newFieldError(at.Field("run"), RuleRequired, "must not be empty"))
	}
	if s.Workdir != "" && hasTraversalSegment(s.Workdir) {
		errs = append(errs, newFieldError(at.Field("workdir"), RulePath, "%q must not contain '..' traversal", s.Workdir))
	}
	if s.Timeout != "" {
		d, err := time.ParseDuration(s.Timeout)
		if err != nil || d <= 0 {
			errs = append(errs, newFieldError(at.Field("timeout"), RuleFormat, "%q must be a positive duration", s.Timeout))
		}
	}
	errs = append(errs, validateEnvMap(at.Field("env"), s.Env))

	return errors.Join(errs...)
}
