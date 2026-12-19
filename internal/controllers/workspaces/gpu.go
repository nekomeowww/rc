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
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/workspacemodel"
)

func (r *WorkspaceReconciler) runtimePodAbsent(ctx context.Context, workspace *workspacesv1alpha1.Workspace) (bool, error) {
	err := r.APIReader.Get(ctx, workspacemodel.RuntimePodKeyOf(workspace), new(corev1.Pod))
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
) (*workspaceobj.PlanRejection, error) {
	existing := new(resourcev1.ResourceClaimTemplate)

	err := r.Get(ctx, client.ObjectKeyFromObject(desired), existing)
	if err != nil {
		if !apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("get ResourceClaimTemplate %s: %w", desired.Name, err)
		}
	} else {
		return workspaceobj.CheckGPUTemplateOwnership(existing, workspace), nil
	}

	err = r.Create(ctx, desired)
	if err == nil {
		return nil, nil
	}

	if !apierrors.IsAlreadyExists(err) {
		return nil, fmt.Errorf("create ResourceClaimTemplate %s: %w", desired.Name, err)
	}

	err = r.APIReader.Get(ctx, client.ObjectKeyFromObject(desired), existing)
	if err != nil {
		return nil, fmt.Errorf("re-fetch ResourceClaimTemplate %s: %w", desired.Name, err)
	}

	return workspaceobj.CheckGPUTemplateOwnership(existing, workspace), nil
}

// workspaceClaimTemplates lists GC candidates, including foreign objects
// that share the label. The caller checks ownership before deletion.
func (r *WorkspaceReconciler) workspaceClaimTemplates(ctx context.Context, workspace *workspacesv1alpha1.Workspace) ([]resourcev1.ResourceClaimTemplate, error) {
	var list resourcev1.ResourceClaimTemplateList

	err := r.List(ctx, &list, client.InNamespace(workspace.Namespace), client.MatchingLabels{
		workspaceobj.WorkspaceManagedByLabel: workspace.Name,
	})
	if err != nil {
		if runtime.IsNotRegisteredError(err) || meta.IsNoMatchError(err) {
			return nil, nil
		}

		return nil, fmt.Errorf("list ResourceClaimTemplates: %w", err)
	}

	return list.Items, nil
}
