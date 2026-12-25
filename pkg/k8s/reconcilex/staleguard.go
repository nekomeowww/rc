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

package reconcilex

import (
	"slices"
	"sync"

	"sigs.k8s.io/controller-runtime/pkg/client"
)

// staleGuard remembers, per reconciled object, the resourceVersions that the
// runner has written past. A pass that fetches one of them from the cache is
// reading a snapshot older than its own write. Skipping that pass is safe:
// the watch event of the write is still on its way and starts the next pass.
//
// This is the expectations idea of the Kubernetes ReplicaSet controller,
// applied to the reconciled object itself. It saves the status patch that a
// stale pass would send to repeat what the previous pass already wrote. The
// state lives in memory, so after a restart the first pass may repeat one
// write, which is harmless.
type staleGuard struct {
	mu       sync.Mutex
	versions map[client.ObjectKey][]string
}

// isStale reports whether version is one that key was written past. A version
// that is not stale proves the cache caught up, so the record is dropped.
func (g *staleGuard) isStale(key client.ObjectKey, version string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()

	if slices.Contains(g.versions[key], version) {
		return true
	}

	delete(g.versions, key)

	return false
}

// record stores the versions a pass wrote past. A pass without writes records
// nothing.
func (g *staleGuard) record(key client.ObjectKey, superseded []string) {
	if len(superseded) == 0 {
		return
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if g.versions == nil {
		g.versions = make(map[client.ObjectKey][]string)
	}

	g.versions[key] = append(g.versions[key], superseded...)
}

func (g *staleGuard) forget(key client.ObjectKey) {
	g.mu.Lock()
	defer g.mu.Unlock()

	delete(g.versions, key)
}
