package devcontainer

import (
	"errors"
	"slices"
)

// SortFeatures returns features in install order. See InstallOrder.
func SortFeatures(features []Feature) ([]Feature, error) {
	order, err := InstallOrder(features)
	if err != nil {
		return nil, err
	}

	sorted := make([]Feature, 0, len(features))
	for _, i := range order {
		sorted = append(sorted, features[i])
	}

	return sorted, nil
}

// InstallOrder returns the indexes of features in install order: a Feature
// comes after every listed Feature its Dependencies name, matched by full
// reference, by repository, or by id. Ties keep the input order. It fails
// on a dependency cycle.
//
// REVIEW: dependsOn only orders features the EnvSpec lists. A dependency it
// does not list is ignored, not fetched or installed (see match), so its
// feature may fail at install time. Decide whether fetching should add it
// or reject the spec.
func InstallOrder(features []Feature) ([]int, error) {
	n := len(features)
	if n <= 1 {
		order := make([]int, n)
		for i := range n {
			order[i] = i
		}

		return order, nil
	}

	// Look a Feature up by full ref, by repository, and by id.
	index := make(map[string]int, n*3)
	for i, f := range features {
		index[f.Ref] = i
		if repo := f.Repository(); repo != "" {
			if _, exists := index[repo]; !exists {
				index[repo] = i
			}
		}
		if id := f.ID(); id != "" {
			if _, exists := index[id]; !exists {
				index[id] = i
			}
		}
	}
	match := func(ref string) (int, bool) {
		if i, ok := index[ref]; ok {
			return i, true
		}
		i, ok := index[repository(ref)]

		return i, ok
	}

	adj := make([][]int, n)
	inDegree := make([]int, n)
	seenEdge := make(map[[2]int]struct{})
	for target, f := range features {
		for _, dep := range f.Dependencies() {
			source, ok := match(dep)
			if !ok || source == target {
				continue
			}
			edge := [2]int{
				source,
				target,
			}
			if _, dup := seenEdge[edge]; dup {
				continue
			}
			seenEdge[edge] = struct{}{}
			adj[source] = append(adj[source], target)
			inDegree[target]++
		}
	}

	// Kahn's algorithm, always taking the smallest ready index so the order
	// is deterministic.
	ready := make([]int, 0, n)
	for i := range n {
		if inDegree[i] == 0 {
			ready = append(ready, i)
		}
	}

	order := make([]int, 0, n)
	for len(ready) > 0 {
		slices.Sort(ready)
		curr := ready[0]
		ready = ready[1:]
		order = append(order, curr)

		for _, next := range adj[curr] {
			inDegree[next]--
			if inDegree[next] == 0 {
				ready = append(ready, next)
			}
		}
	}

	if len(order) != n {
		return nil, errors.New("cyclic dependency detected among dev container features")
	}

	return order, nil
}
