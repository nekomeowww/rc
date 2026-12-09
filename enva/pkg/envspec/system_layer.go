package envspec

import (
	"errors"
	"strings"
)

// SystemLayer represents a single ordered build step: either a Dev Container Feature or a shell run command.
type SystemLayer struct {
	Name    string               `json:"name,omitempty"    yaml:"name,omitempty"`
	Feature *DevContainerFeature `json:"feature,omitempty" yaml:"feature,omitempty"`
	Run     string               `json:"run,omitempty"     yaml:"run,omitempty"`
	Env     map[string]EnvValue  `json:"env,omitempty"     yaml:"env,omitempty"`
}

// Kind returns what the layer installs, or "" when it names neither a
// feature nor a run script. Validate rejects such a layer, and one that
// names both.
func (l SystemLayer) Kind() SystemLayerKind {
	switch {
	case l.Feature != nil:
		return SystemLayerKindFeature
	case strings.TrimSpace(l.Run) != "":
		return SystemLayerKindRun
	default:
		return ""
	}
}

func (l SystemLayer) validate(at fieldPath) error {
	hasFeature := l.Feature != nil

	hasRun := strings.TrimSpace(l.Run) != ""

	if !hasFeature && !hasRun {
		return newFieldError(at, RuleExclusive, "must specify either feature or run")
	}

	if hasFeature && hasRun {
		return newFieldError(at, RuleExclusive, "must not specify both feature and run")
	}

	var errs []error
	if hasFeature {
		errs = append(errs, l.Feature.validate(at.Field("feature")))
	}

	errs = append(errs, validateEnvMap(at.Field("env"), l.Env))

	return errors.Join(errs...)
}
