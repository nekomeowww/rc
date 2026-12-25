/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package yamlx

import (
	"fmt"
	"slices"
	"strings"

	"sigs.k8s.io/yaml"
)

// MarshalSorted marshals entries under a top-level YAML mapping key, sorted
// lexicographically by name so an unchanged set renders identical bytes. A nil
// slice is marshaled as an empty YAML sequence rather than null.
func MarshalSorted[T any](key string, entries []T, name func(T) string) ([]byte, error) {
	if len(entries) > 1 && name == nil {
		return nil, fmt.Errorf("marshal sorted yaml %s: name function is required for %d entries", key, len(entries))
	}

	sorted := slices.Clone(entries)
	if len(sorted) > 1 {
		slices.SortFunc(sorted, func(a, b T) int {
			return strings.Compare(name(a), name(b))
		})
	}

	if sorted == nil {
		sorted = make([]T, 0)
	}

	data, err := yaml.Marshal(map[string][]T{key: sorted})
	if err != nil {
		return nil, fmt.Errorf("marshal sorted yaml %s: %w", key, err)
	}

	return data, nil
}
