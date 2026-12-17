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
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/pkg/k8s/resourceclaim"
)

const (
	// workspaceGPUClaimName is the PodResourceClaim name synthesized from
	// Workspace.spec.gpu when gpu.mode is "DRA".
	workspaceGPUClaimName = "rc-gpu"

	reasonDRAPlanInvalid    = "InvalidDRAConfiguration"
	reasonDRATemplateFailed = "DRATemplateConflict"
)

// GPUResourceNames are the extended resources that a Workspace's spec.gpu
// fields become on its runtime container.
type GPUResourceNames struct {
	// Count receives spec.gpu.count.
	Count corev1.ResourceName
	// Memory receives spec.gpu.memory in whole MiB.
	Memory corev1.ResourceName
	// Cores receives spec.gpu.cores, a percentage of each GPU.
	Cores corev1.ResourceName
}

// DefaultGPUResourceNames returns the resource names HAMi registers when its
// nvidia.resourceCountName, nvidia.resourceMemoryName, and
// nvidia.resourceCoreName settings keep their defaults. A HAMi install with
// other names needs the controller flags instead.
// https://github.com/Project-HAMi/HAMi/blob/v2.6.0/docs/config.md
func DefaultGPUResourceNames() GPUResourceNames {
	return GPUResourceNames{
		Count:  corev1.ResourceName(managerconfig.DefaultGPUResource),
		Memory: corev1.ResourceName(managerconfig.DefaultGPUMemoryResource),
		Cores:  corev1.ResourceName(managerconfig.DefaultGPUCoresResource),
	}
}

// Validate reports a name that is not a qualified extended resource name.
func (names GPUResourceNames) Validate() error {
	for flag, name := range map[string]corev1.ResourceName{
		"count":  names.Count,
		"memory": names.Memory,
		"cores":  names.Cores,
	} {
		if problems := validation.IsQualifiedName(string(name)); len(problems) > 0 {
			return fmt.Errorf("GPU %s resource name %q is invalid: %s", flag, name, problems[0])
		}
	}

	return nil
}

// plannedWorkspaceGPU is the pure Layer 1 IR for a Workspace's GPU and DRA
// ResourceClaim configuration (both Extended and DRA modes).
type plannedWorkspaceGPU struct {
	resourceclaim.PodPlan

	DesiredTemplate *resourcev1.ResourceClaimTemplate
}

// planWorkspaceGPU computes the Workspace's container resources, optional
// synthesized DRA ResourceClaimTemplate, merged Pod/Container claims, and
// order-independent claims hash without performing any cluster I/O.
func planWorkspaceGPU(
	workspace *workspacesv1alpha1.Workspace,
	mgrCfg reconciledManagerConfig,
) (plannedWorkspaceGPU, *planRejection) {
	var (
		desiredTemplate *resourcev1.ResourceClaimTemplate
		synthesized     *corev1.PodResourceClaim
		extendedGPU     corev1.ResourceList
	)

	if mgrCfg.gpuMode == managerconfig.GPUModeDRA {
		if workspace.Spec.GPU != nil && workspace.Spec.GPU.Count > 0 {
			tmpl, rej := buildWorkspaceGPUTemplate(workspace, mgrCfg.gpuDRA)
			if rej != nil {
				return plannedWorkspaceGPU{}, rej
			}

			desiredTemplate = tmpl
			synthesized = &corev1.PodResourceClaim{
				Name:                      workspaceGPUClaimName,
				ResourceClaimTemplateName: ptr.To(tmpl.Name),
			}
		}
	} else {
		extendedGPU = extendedGPUResources(workspace.Spec.GPU, mgrCfg.gpuResources)
	}

	podPlan, err := resourceclaim.PlanForPod(resourceclaim.PodPlanInput{
		BaseResources:     workspace.Spec.Resources,
		ExtendedResources: extendedGPU,
		SynthesizedClaim:  synthesized,
		UserClaims:        workspace.Spec.ResourceClaims,
	})
	if err != nil {
		return plannedWorkspaceGPU{}, permanentRejection(reasonDRAPlanInvalid, err.Error())
	}

	return plannedWorkspaceGPU{
		PodPlan:         podPlan,
		DesiredTemplate: desiredTemplate,
	}, nil
}

func buildWorkspaceGPUTemplate(
	workspace *workspacesv1alpha1.Workspace,
	draCfg *managerconfig.GPUDRAConfig,
) (*resourcev1.ResourceClaimTemplate, *planRejection) {
	deviceClass := strings.TrimSpace(workspace.Spec.GPU.DeviceClassName)
	if deviceClass == "" && draCfg != nil {
		deviceClass = strings.TrimSpace(draCfg.DeviceClassName)
	}

	if deviceClass == "" {
		return nil, permanentRejection(
			reasonDRAPlanInvalid,
			"gpu.mode is DRA but neither spec.gpu.deviceClassName nor manager gpu.dra.deviceClassName is set",
		)
	}

	var memKey, coresKey string
	if draCfg != nil {
		memKey = draCfg.MemoryCapacityKey
		coresKey = draCfg.CoresCapacityKey
	}

	ownerRef := metav1.NewControllerRef(workspace, workspacesv1alpha1.SchemeGroupVersion.WithKind("Workspace"))

	tmpl, err := resourceclaim.BuildGPUTemplate(resourceclaim.GPUTemplateSpec{
		Namespace: workspace.Namespace,
		OwnerName: workspace.Name,
		OwnerRef:  *ownerRef,
		Request: resourceclaim.GPURequest{
			DeviceClassName:   deviceClass,
			Count:             int64(workspace.Spec.GPU.Count),
			Memory:            workspace.Spec.GPU.Memory,
			MemoryCapacityKey: memKey,
			Cores:             int64(workspace.Spec.GPU.Cores),
			CoresCapacityKey:  coresKey,
		},
		Labels: map[string]string{
			workspaceManagedByLabel: workspace.Name,
		},
	})
	if err != nil {
		return nil, permanentRejection(reasonDRAPlanInvalid, err.Error())
	}

	return tmpl, nil
}

// reconcileWorkspaceDRA performs the Layer 3 K8s I/O for a plannedWorkspaceGPU:
// ensuring the immutable ResourceClaimTemplate (verifying controller ownership
// and non-terminating state) and garbage-collecting superseded templates once
// no runtime Pod references them.
func (r *WorkspaceReconciler) reconcileWorkspaceDRA(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	gpuPlan plannedWorkspaceGPU,
) (*planRejection, error) {
	activeTemplateName := ""

	if gpuPlan.DesiredTemplate != nil {
		rej, err := r.ensureResourceClaimTemplate(ctx, workspace, gpuPlan.DesiredTemplate)
		if err != nil || rej != nil {
			return rej, err
		}

		activeTemplateName = gpuPlan.DesiredTemplate.Name
	}

	absent, err := r.runtimePodAbsent(ctx, workspace)
	if err != nil {
		return nil, err
	}

	if absent {
		err = r.cleanupSupersededClaimTemplates(ctx, workspace, activeTemplateName)
		if err != nil {
			return nil, err
		}
	}

	return nil, nil
}

func (r *WorkspaceReconciler) runtimePodAbsent(ctx context.Context, workspace *workspacesv1alpha1.Workspace) (bool, error) {
	reader := r.APIReader
	if reader == nil {
		reader = r.Client
	}

	if reader == nil {
		return workspace.Status.RuntimePodName == "", nil
	}

	err := reader.Get(ctx, workspaceRuntimePodKey(workspace), new(corev1.Pod))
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
) (*planRejection, error) {
	existing := new(resourcev1.ResourceClaimTemplate)

	err := r.Get(ctx, client.ObjectKeyFromObject(desired), existing)
	if err != nil {
		if !apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("get ResourceClaimTemplate %s: %w", desired.Name, err)
		}
	} else {
		return checkGPUTemplateOwnership(existing, workspace), nil
	}

	err = r.Create(ctx, desired)
	if err == nil {
		return nil, nil
	}

	if !apierrors.IsAlreadyExists(err) {
		return nil, fmt.Errorf("create ResourceClaimTemplate %s: %w", desired.Name, err)
	}

	err = r.Get(ctx, client.ObjectKeyFromObject(desired), existing)
	if err != nil {
		return nil, fmt.Errorf("re-fetch ResourceClaimTemplate %s: %w", desired.Name, err)
	}

	return checkGPUTemplateOwnership(existing, workspace), nil
}

func checkGPUTemplateOwnership(
	existing *resourcev1.ResourceClaimTemplate,
	workspace *workspacesv1alpha1.Workspace,
) *planRejection {
	if !metav1.IsControlledBy(existing, workspace) {
		return permanentRejection(
			reasonDRATemplateFailed,
			fmt.Sprintf("ResourceClaimTemplate %s exists but is not owned by Workspace %s", existing.Name, workspace.Name),
		)
	}

	if !existing.DeletionTimestamp.IsZero() {
		return retryableRejection(
			reasonDRATemplateFailed,
			fmt.Sprintf("ResourceClaimTemplate %s is terminating", existing.Name),
		)
	}

	return nil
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
		workspaceManagedByLabel: workspace.Name,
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

// workspaceResources returns spec.resources with spec.gpu added to both the
// requests and the limits under names. Without spec.gpu it returns
// spec.resources unchanged, so the runtime topology hash stays the same.
func workspaceResources(spec workspacesv1alpha1.WorkspaceSpec, names GPUResourceNames) corev1.ResourceRequirements {
	added := extendedGPUResources(spec.GPU, names)
	if len(added) == 0 {
		return spec.Resources
	}

	plan, _ := resourceclaim.PlanForPod(resourceclaim.PodPlanInput{
		BaseResources:     spec.Resources,
		ExtendedResources: added,
	})

	return plan.Resources
}

func extendedGPUResources(gpu *workspacesv1alpha1.WorkspaceGPU, names GPUResourceNames) corev1.ResourceList {
	if gpu == nil {
		return nil
	}

	added := corev1.ResourceList{}
	if gpu.Count > 0 {
		added[names.Count] = *resource.NewQuantity(int64(gpu.Count), resource.DecimalSI)
	}

	if gpu.Memory != nil {
		// NOTICE: HAMi counts device memory in MiB: nvidia.com/gpumem: 3000 is
		// about 3G. Round up so a request never gets less than it asked for.
		// https://github.com/Project-HAMi/HAMi/blob/v2.6.0/README.md
		mebibytes := (gpu.Memory.Value() + 1<<20 - 1) >> 20
		added[names.Memory] = *resource.NewQuantity(mebibytes, resource.DecimalSI)
	}

	if gpu.Cores > 0 {
		added[names.Cores] = *resource.NewQuantity(int64(gpu.Cores), resource.DecimalSI)
	}

	return added
}
