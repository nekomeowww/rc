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

package workspacectrl

import (
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const reasonDependenciesResolved = "Resolved"

// observeDependencies resolves, from the cache, the ConfigMaps, Secrets,
// services, Repositories, and Worktrees the runtime Pod uses. A missing or
// unready dependency is reported; its watch wakes the Workspace when it
// changes.
func observeDependencies(state *workspaceState) (reconcilex.Observation, error) {
	if !state.planned {
		return reconcilex.Unknown(reconcilex.ReasonBlocked, "Waiting for the Workspace plan"), nil
	}

	err := state.ws.ResolveDependencies(state.session)
	if err != nil {
		return state.blocked(err)
	}

	return reconcilex.Healthy(reasonDependenciesResolved, "Workspace dependencies are available"), nil
}
