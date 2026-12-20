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
	resourcev1 "k8s.io/api/resource/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/runtimepods"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
)

// reconcileWorkspaceDRA performs the Layer 3 K8s I/O for a plannedWorkspaceGPU:
// ensuring the immutable ResourceClaimTemplate (verifying controller ownership
// and non-terminating state) and garbage-collecting superseded templates once
// no runtime Pod references them.
func (r *WorkspaceReconciler) reconcileWorkspaceDRA(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	gpuPlan workspaceobj.PlannedWorkspaceGPU,
) error {
	activeTemplateName := ""

	if gpuPlan.DesiredTemplate != nil {
		err := r.ensureResourceClaimTemplate(ctx, workspace, gpuPlan.DesiredTemplate)
		if err != nil {
			return err
		}

		activeTemplateName = gpuPlan.DesiredTemplate.Name
	}

	absent, err := r.runtimePodAbsent(ctx, workspace)
	if err != nil {
		return err
	}

	if absent {
		err = r.cleanupSupersededClaimTemplates(ctx, workspace, activeTemplateName)
		if err != nil {
			return err
		}
	}

	return nil
}

func (r *WorkspaceReconciler) runtimePodAbsent(ctx context.Context, workspace *workspacesv1alpha1.Workspace) (bool, error) {
	reader := r.APIReader
	if reader == nil {
		reader = r.Client
	}

	if reader == nil {
		return workspace.Status.RuntimePodName == "", nil
	}

	err := reader.Get(ctx, runtimepods.KeyOf(workspace), new(corev1.Pod))
	if err != nil {
		if apierrors.IsNotFound(err) {
			return true, nil
		}

		return false, fmt.Errorf("check runtime Pod absence before ResourceClaimTemplate GC: %w", err)
	}

	return false, nil
}

func (r *WorkspaceReconciler) ensureResourceClaimTemplate(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	desired *resourcev1.ResourceClaimTemplate,
) error {
	existing := new(resourcev1.ResourceClaimTemplate)

	err := r.Get(ctx, client.ObjectKeyFromObject(desired), existing)
	if err != nil {
		if !apierrors.IsNotFound(err) {
			return fmt.Errorf("get ResourceClaimTemplate %s: %w", desired.Name, err)
		}
	} else {
		return workspaceobj.CheckGPUTemplateOwnership(existing, workspace)
	}

	err = r.Create(ctx, desired)
	if err == nil {
		return nil
	}

	if !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("create ResourceClaimTemplate %s: %w", desired.Name, err)
	}

	err = r.Get(ctx, client.ObjectKeyFromObject(desired), existing)
	if err != nil {
		return fmt.Errorf("re-fetch ResourceClaimTemplate %s: %w", desired.Name, err)
	}

	return workspaceobj.CheckGPUTemplateOwnership(existing, workspace)
}

// cleanupSupersededClaimTemplates deletes Workspace-owned ResourceClaimTemplates
// whose name no longer matches activeTemplateName (immutable templates replaced
// by a GPU resize or DRA-to-Extended mode switch).
func (r *WorkspaceReconciler) cleanupSupersededClaimTemplates(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	activeTemplateName string,
) error {
	var list resourcev1.ResourceClaimTemplateList

	err := r.List(ctx, &list, client.InNamespace(workspace.Namespace), client.MatchingLabels{
		workspaceobj.WorkspaceManagedByLabel: workspace.Name,
	})
	if err != nil {
		if runtime.IsNotRegisteredError(err) || meta.IsNoMatchError(err) {
			return nil
		}

		return fmt.Errorf("list ResourceClaimTemplates: %w", err)
	}

	for i := range list.Items {
		item := &list.Items[i]
		if item.Name == activeTemplateName || !metav1.IsControlledBy(item, workspace) {
			continue
		}

		err = r.Delete(ctx, item)
		if err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("delete stale ResourceClaimTemplate %s: %w", item.Name, err)
		}
	}

	return nil
}
