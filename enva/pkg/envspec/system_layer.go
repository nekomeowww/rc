package envspec

import "strings"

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
