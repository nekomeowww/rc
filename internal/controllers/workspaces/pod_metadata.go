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
	"fmt"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
)

// reconcileRuntimePodMetadata updates labels and annotations on a running
// runtime Pod in place. Pod metadata is mutable, so this never restarts it.
func (r *WorkspaceReconciler) reconcileRuntimePodMetadata(ctx context.Context, workspace *workspacesv1alpha1.Workspace, pod *corev1.Pod) error {
	before := pod.DeepCopy()

	if !workspaceobj.ApplyWorkspacePodMetadata(pod, workspace.Spec.PodMetadata) {
		return nil
	}

	err := r.Patch(ctx, pod, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
	if err != nil {
		return fmt.Errorf("update Workspace runtime Pod metadata: %w", err)
	}

	logf.FromContext(ctx).Info("Updated Workspace runtime Pod metadata", "name", pod.Name)

	return nil
}
