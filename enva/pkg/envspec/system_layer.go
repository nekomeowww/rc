package envspec

import (
	"fmt"
	"strings"

	"github.com/nekomeowww/rc/enva/pkg/step"
)

// SystemLayer represents a single ordered build step: either a Dev Container Feature or a shell run command.
type SystemLayer struct {
	Name    string               `json:"name,omitempty" yaml:"name,omitempty"`
	Feature *DevContainerFeature `json:"feature,omitempty" yaml:"feature,omitempty"`
	Run     string               `json:"run,omitempty" yaml:"run,omitempty"`
	Env     map[string]EnvValue  `json:"env,omitempty" yaml:"env,omitempty"`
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

// RunStep returns the step of a run layer at index in its system section:
// named by the layer, or system-run-<index> without a name, running its
// script. The caller adds the environment the step runs with.
func (l SystemLayer) RunStep(index int) step.Step {
	name := l.Name
	if name == "" {
		name = fmt.Sprintf("system-run-%d", index)
	}

	return step.Step{
		Name:   name,
		Script: l.Run,
	}
}
