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
	"strings"

	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/pkg/k8s/metav1x"
	"github.com/nekomeowww/rc/pkg/k8s/resourceclaim"
)

const draOwnerLabelKey = "workspaces.rc.ayaka.io/workspace"

func (r *WorkspaceReconciler) reconcileWorkspaceDRA(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
	mgrCfg reconciledManagerConfig,
) (string, string, error) {
	var (
		synthesized        *corev1.PodResourceClaim
		activeTemplateName string
	)

	if mgrCfg.gpuMode == managerconfig.GPUModeDRA && workspace.Spec.GPU != nil && workspace.Spec.GPU.Count > 0 {
		deviceClassName := strings.TrimSpace(workspace.Spec.GPU.DeviceClassName)
		memKey := ""
		coresKey := ""

		if mgrCfg.gpuDRA != nil {
			if deviceClassName == "" {
				deviceClassName = strings.TrimSpace(mgrCfg.gpuDRA.DeviceClassName)
			}

			memKey = mgrCfg.gpuDRA.MemoryCapacityKey
			coresKey = mgrCfg.gpuDRA.CoresCapacityKey
		}

		if deviceClassName == "" {
			return reasonIncompatibleRuntimeCapabilities,
				"gpu.mode is dra but no deviceClassName is configured on spec.gpu or rc-manager-config", nil
		}

		ownerRef := metav1x.NewControllerOwnerRef(workspace, workspacesv1alpha1.GroupVersion.WithKind("Workspace"))

		tmpl, err := resourceclaim.BuildGPUTemplate(
			workspace.Namespace,
			workspace.Name,
			ownerRef,
			resourceclaim.GPURequest{
				DeviceClassName:   deviceClassName,
				Count:             int64(workspace.Spec.GPU.Count),
				Memory:            workspace.Spec.GPU.Memory,
				MemoryCapacityKey: memKey,
				Cores:             int64(workspace.Spec.GPU.Cores),
				CoresCapacityKey:  coresKey,
			},
			map[string]string{
				draOwnerLabelKey: workspace.Name,
			},
		)
		if err != nil {
			return reasonIncompatibleRuntimeCapabilities, err.Error(), nil //nolint:nilerr // permanent user-facing rejection
		}

		err = r.ensureResourceClaimTemplate(ctx, tmpl)
		if err != nil {
			return "", "", fmt.Errorf("ensure ResourceClaimTemplate %s: %w", tmpl.Name, err)
		}

		activeTemplateName = tmpl.Name
		synthesized = &corev1.PodResourceClaim{
			Name:                      resourceclaim.ReservedWorkspaceGPUClaimName,
			ResourceClaimTemplateName: ptr.To(tmpl.Name),
		}
	}

	merged, err := resourceclaim.MergePodClaims(synthesized, workspace.Spec.ResourceClaims)
	if err != nil {
		return reasonIncompatibleRuntimeCapabilities, err.Error(), nil //nolint:nilerr // permanent user-facing rejection
	}

	resolved.podResourceClaims = merged
	resolved.containerResourceClaims = resourceclaim.BuildContainerClaims(merged)
	resolved.activeGPUTemplateName = activeTemplateName

	if workspace.Status.RuntimePodName == "" {
		_ = r.gcStaleGPUTemplates(ctx, workspace, activeTemplateName)
	}

	return "", "", nil
}

func (r *WorkspaceReconciler) ensureResourceClaimTemplate(
	ctx context.Context,
	desired *resourcev1.ResourceClaimTemplate,
) error {
	existing := &resourcev1.ResourceClaimTemplate{}

	err := r.Get(ctx, client.ObjectKeyFromObject(desired), existing)
	if err == nil {
		return nil
	}

	if !apierrors.IsNotFound(err) {
		return fmt.Errorf("get ResourceClaimTemplate %s: %w", desired.Name, err)
	}

	err = r.Create(ctx, desired)
	if err != nil && !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("create ResourceClaimTemplate %s: %w", desired.Name, err)
	}

	return nil
}

func (r *WorkspaceReconciler) gcStaleGPUTemplates(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	activeTemplateName string,
) error {
	var list resourcev1.ResourceClaimTemplateList

	err := r.List(ctx, &list, client.InNamespace(workspace.Namespace), client.MatchingLabels{
		draOwnerLabelKey: workspace.Name,
	})
	if err != nil {
		return fmt.Errorf("list ResourceClaimTemplates: %w", err)
	}

	stale := resourceclaim.ListStaleTemplates(list.Items, activeTemplateName)
	for i := range stale {
		err := r.Delete(ctx, &stale[i])
		if err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("delete stale ResourceClaimTemplate %s: %w", stale[i].Name, err)
		}
	}

	return nil
}
