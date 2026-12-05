package envspec

import (
	"errors"
	"strings"
	"time"

	"github.com/nekomeowww/rc/enva/pkg/fspath"
)

// LifecycleStep describes an initialization or maintenance shell step.
type LifecycleStep struct {
	Name    string              `json:"name,omitempty" yaml:"name,omitempty"`
	Workdir string              `json:"workdir,omitempty" yaml:"workdir,omitempty"`
	Timeout string              `json:"timeout,omitempty" yaml:"timeout,omitempty"`
	Env     map[string]EnvValue `json:"env,omitempty" yaml:"env,omitempty"`
	Run     string              `json:"run" yaml:"run"`
	// OS gates the step to one operating system, so one EnvSpec can be
	// replayed on several. A step without it runs on every OS.
	OS OS `json:"os,omitempty" yaml:"os,omitempty"`
}

func (s LifecycleStep) validate(at fieldPath) error {
	var errs []error
	if strings.TrimSpace(s.Run) == "" {
		errs = append(errs, newFieldError(at.Field("run"), RuleRequired, "must not be empty"))
	}
	if s.OS != "" && !s.OS.Valid() {
		errs = append(errs, enumError(at.Field("os"), osValues, s.OS))
	}
	if s.Workdir != "" {
		if err := validateStepWorkdir(s.Workdir); err != nil {
			errs = append(errs, newFieldError(at.Field("workdir"), RulePath, "%v", err))
		}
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

// validateStepWorkdir checks that workdir is "~", "~/..." (clean relative),
// an absolute slash path, or a clean relative slash path.
func validateStepWorkdir(workdir string) error {
	if workdir == "~" {
		return nil
	}
	if rest, ok := strings.CutPrefix(workdir, "~/"); ok {
		_, err := fspath.NewRel(rest)
		return err
	}
	if strings.HasPrefix(workdir, "/") {
		_, err := fspath.NewAbs(workdir)
		return err
	}
	_, err := fspath.NewRel(workdir)

	return err
}
