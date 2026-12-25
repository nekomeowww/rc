package devcontainer

import (
	"errors"
	"slices"

	"github.com/samber/lo"
	"golang.org/x/exp/collection/set"
)

// SortByInstallOrder returns items in the install order of the Features
// feature returns for them. See ComputeInstallOrder.
func SortByInstallOrder[T any](items []T, feature func(T) Feature) ([]T, error) {
	features := lo.Map(items, func(item T, _ int) Feature { return feature(item) })

	order, err := ComputeInstallOrder(features)
	if err != nil {
		return nil, err
	}

	sorted := make([]T, 0, len(items))
	for _, i := range order {
		sorted = append(sorted, items[i])
	}

	return sorted, nil
}

// ComputeInstallOrder computes the indexes of features in install order: a
// Feature comes after every listed Feature its Dependencies name, matched by
// full reference, by repository, or by id. Ties keep the input order. It fails
// on a dependency cycle.
//
// REVIEW: dependsOn only orders features the EnvSpec lists. A dependency it
// does not list is ignored, not fetched or installed (see match), so its
// feature may fail at install time. Decide whether fetching should add it
// or reject the spec.
func ComputeInstallOrder(features []Feature) ([]int, error) {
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
	seenEdge := make(set.Set[[2]int])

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
			if seenEdge.Contains(edge) {
				continue
			}

			seenEdge.Insert(edge)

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
