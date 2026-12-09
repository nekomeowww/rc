package envspec

import (
	"errors"
	"strings"

	"github.com/nekomeowww/rc/enva/pkg/fspath"
)

// RuntimeSpec describes runtime process environment, PATH prepends, and interactive shell hooks.
type RuntimeSpec struct {
	Workdir     string              `json:"workdir,omitempty"     yaml:"workdir,omitempty"`
	Env         map[string]EnvValue `json:"env,omitempty"         yaml:"env,omitempty"`
	PathPrepend []string            `json:"pathPrepend,omitempty" yaml:"pathPrepend,omitempty"`
	ShellHook   string              `json:"shellHook,omitempty"   yaml:"shellHook,omitempty"`
}

func (r RuntimeSpec) validate(at fieldPath) error {
	var errs []error

	if r.Workdir != "" {
		_, err := fspath.NewAbs(r.Workdir)
		if err != nil {
			errs = append(errs, newFieldError(at.Field("workdir"), RulePath, "%v", err))
		}
	}

	errs = append(errs, validateEnvMap(at.Field("env"), r.Env))

	for i, entry := range r.PathPrepend {
		if strings.TrimSpace(entry) == "" {
			errs = append(errs, newFieldError(at.Field("pathPrepend").Index(i), RuleRequired, "must not be empty"))
		}
	}

	return errors.Join(errs...)
}
