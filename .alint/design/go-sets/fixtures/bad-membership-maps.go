package fixtures

type Volume struct {
	Name string
}

// uniqueNames drops repeated volume names and keeps the first occurrence.
func uniqueNames(volumes []Volume) []string {
	seen := map[string]bool{} // alint-expect: map[string]bool only stores true and tests membership; use set.Set[string]
	names := make([]string, 0, len(volumes))
	for _, v := range volumes {
		if seen[v.Name] {
			continue
		}
		seen[v.Name] = true
		names = append(names, v.Name)
	}

	return names
}

// allowedVerb reports whether verb may be used in a policy rule.
func allowedVerb(verb string) bool {
	allowed := map[string]struct{}{ // alint-expect: map[string]struct{} used only as a set; use set.Of("get", "list", "watch")
		"get":   {},
		"list":  {},
		"watch": {},
	}
	_, ok := allowed[verb]

	return ok
}

type tracker struct {
	active map[string]struct{} // alint-expect: unexported field used only for Insert/Delete/Contains; use set.Set[string]
}

func newTracker() *tracker {
	return &tracker{active: make(map[string]struct{})}
}

func (t *tracker) start(id string)  { t.active[id] = struct{}{} }
func (t *tracker) finish(id string) { delete(t.active, id) }

func (t *tracker) running(id string) bool {
	_, ok := t.active[id]
	return ok
}

// shared returns the keys present in both inputs.
func shared(a, b map[string]struct{}) map[string]struct{} {
	out := make(map[string]struct{})
	for k := range a { // alint-expect: hand-written set intersection; use set.Set.Intersection
		if _, ok := b[k]; ok {
			out[k] = struct{}{}
		}
	}

	return out
}
