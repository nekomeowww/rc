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

package environmentctrl

import (
	"k8s.io/apimachinery/pkg/api/meta"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// resizeEditor applies spec.resources to the running editor Pod in place,
// through the pods/resize subresource, and reports the editor's resources in
// status.allocatedResources and the ResourcesResizing condition.
func resizeEditor(pass *environmentPass) (reconcilex.Observation, error) {
	env := pass.Object()

	editor := pass.ownedEditor()
	if editor == nil || !editor.DeletionTimestamp.IsZero() {
		env.Status.AllocatedResources = nil
		meta.RemoveStatusCondition(&env.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionResourcesResizing)

		return reconcilex.Observation{}, nil
	}

	if pass.commitPending() {
		// The commit stops the editor.
		return reconcilex.Observation{}, nil
	}

	// TODO: SyncPodResources patches the Pod through the deprecated
	// reconcilex.Session. Split it into a pure resize plan and a write in
	// this phase when the Workspace controller moves off it (T3/T10 of the
	// reconcile redesign).
	allocated, condition, err := workspaceobj.SyncPodResources(reconcilex.NewSession(pass, pass.Kube()), editor, env.Spec.Resources)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	workspaceobj.ApplyEnvironmentResourceResizeStatus(env, allocated, condition)

	return reconcilex.Observation{}, nil
}
