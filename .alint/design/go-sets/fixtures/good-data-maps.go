package fixtures

import (
	"github.com/samber/lo"
	"golang.org/x/exp/collection/set"
)

// A set already expresses membership.
func hasDuplicates(names []string) bool {
	seen := set.Of[string]()
	for _, n := range names {
		if !seen.Insert(n) {
			return true
		}
	}

	return false
}

// The value carries data: false means "explicitly disabled", missing means "default".
func featureEnabled(overrides map[string]bool, name string, def bool) bool {
	if v, ok := overrides[name]; ok {
		return v
	}

	return def
}

// Values are computed booleans, not membership markers.
func readiness(pods []PodState) map[string]bool {
	return lo.SliceToMap(pods, func(p PodState) (string, bool) { return p.Name, p.Ready })
}

type PodState struct {
	Name  string
	Ready bool
}

// Counters carry data.
func countByName(names []string) map[string]int {
	counts := make(map[string]int)
	for _, n := range names {
		counts[n]++
	}

	return counts
}

// Exported and wire-format types keep their declared shape.
type Policy struct {
	AllowedKinds map[string]bool `json:"allowedKinds,omitempty"`
}

// An exported API parameter keeps its declared type.
func FilterAllowed(kinds []string, allowed map[string]bool) []string {
	return lo.Filter(kinds, func(k string, _ int) bool { return allowed[k] })
}
