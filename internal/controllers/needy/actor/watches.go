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

package actorctrl

import (
	"github.com/samber/lo"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	needyobj "github.com/nekomeowww/rc/internal/objects/workspaces/needy"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// executorWorkspaces indexes Actors by the Workspaces they use as executors,
// so a Workspace event wakes only those Actors.
var executorWorkspaces = reconcilex.FieldIndex[*workspacesv1alpha1.Actor]{
	Field: executorWorkspaceIndex,
	Extract: func(actor *workspacesv1alpha1.Actor) []string {
		return lo.FilterMap(actor.Spec.Executors, func(binding workspacesv1alpha1.ActorExecutor, _ int) (string, bool) {
			if binding.WorkspaceRef == nil {
				return "", false
			}

			return binding.WorkspaceRef.Name, binding.WorkspaceRef.Name != ""
		})
	},
}

// daemonDemand indexes the Actors that need their namespace's daemon, so a
// daemon Deployment event wakes only those Actors.
var daemonDemand = reconcilex.FieldIndex[*workspacesv1alpha1.Actor]{
	Field: daemonDemandIndex,
	Extract: func(actor *workspacesv1alpha1.Actor) []string {
		if !needyobj.ActorNeedsDaemon(actor) {
			return nil
		}

		return []string{needsDaemonValue}
	},
}
