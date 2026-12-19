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

package workspaces

import (
	"context"

	"github.com/samber/lo"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

const (
	// environmentRevisionsKept is how many of the newest revisions garbage
	// collection keeps besides the pinned ones.
	environmentRevisionsKept = 3
	// environmentReferenceIndex indexes Workspaces by the WorkspaceEnvironments
	// they list in spec.environments or pin in status.environments.
	environmentReferenceIndex = "workspaces.rc.ayaka.io/environment-references"
)

// deleteOwned deletes object when environment controls it. A missing object
// is already deleted, and one that another owner controls is left alone.
func (r *WorkspaceEnvironmentReconciler) deleteOwned(ctx context.Context, environment *workspacesv1alpha1.WorkspaceEnvironment, object client.Object) error {
	err := r.apiReader().Get(ctx, client.ObjectKeyFromObject(object), object)
	if err != nil {
		return client.IgnoreNotFound(err)
	}

	if !metav1.IsControlledBy(object, environment) {
		return nil
	}

	uid := object.GetUID()

	return client.IgnoreNotFound(r.Delete(ctx, object, client.Preconditions{UID: &uid}))
}

// environmentReferenceNames indexes a Workspace by the WorkspaceEnvironments
// it lists or pins.
func environmentReferenceNames(object client.Object) []string {
	workspace, ok := object.(*workspacesv1alpha1.Workspace)
	if !ok {
		return nil
	}

	names := lo.Map(workspace.Spec.Environments, func(entry workspacesv1alpha1.WorkspaceEnvironmentReference, _ int) string { return entry.Name })
	names = append(names, lo.Map(workspace.Status.Environments, func(pin workspacesv1alpha1.PinnedEnvironment, _ int) string { return pin.Name })...)

	return lo.Uniq(names)
}
