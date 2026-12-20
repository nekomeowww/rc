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
	"fmt"

	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/utils/ptr"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/resourceclaim"
)

const (
	// WorkspaceGPUClaimName is the PodResourceClaim name synthesized from
	// Workspace.spec.gpu when gpu.mode is "DRA".
	WorkspaceGPUClaimName = "rc-gpu"

	ReasonDRAPlanInvalid    = "InvalidDRAConfiguration"
	ReasonDRATemplateFailed = "DRATemplateConflict"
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

// PlannedWorkspaceGPU is the pure Layer 1 IR for a Workspace's GPU and DRA
// ResourceClaim configuration (both Extended and DRA modes).
type PlannedWorkspaceGPU struct {
	resourceclaim.PodPlan

	DesiredTemplate *resourcev1.ResourceClaimTemplate
}

// PlanGPU computes the Workspace's container resources, optional
// synthesized DRA ResourceClaimTemplate, merged Pod/Container claims, and
// order-independent claims hash without performing any cluster I/O.
func PlanGPU(
	workspace *workspacesv1alpha1.Workspace,
	gpu managerconfig.GPUConfig,
) (PlannedWorkspaceGPU, error) {
	var (
		desiredTemplate *resourcev1.ResourceClaimTemplate
		synthesized     *corev1.PodResourceClaim
		extendedGPU     corev1.ResourceList
	)

	if gpu.Mode == managerconfig.GPUModeDRA {
		if workspace.Spec.GPU != nil && workspace.Spec.GPU.Count > 0 {
			tmpl, err := buildWorkspaceGPUTemplate(workspace, gpu.ResolveDRA(workspace.Spec.GPU.DeviceClassName))
			if err != nil {
				return PlannedWorkspaceGPU{}, err
			}

			desiredTemplate = tmpl
			synthesized = &corev1.PodResourceClaim{
				Name:                      WorkspaceGPUClaimName,
				ResourceClaimTemplateName: ptr.To(tmpl.Name),
			}
		}
	} else {
		extendedGPU = extendedGPUResources(workspace.Spec.GPU, gpuResourcesFromManagerConfig(gpu))
	}

	podPlan, err := resourceclaim.PlanForPod(resourceclaim.PodPlanInput{
		BaseResources:     workspace.Spec.Resources,
		ExtendedResources: extendedGPU,
		SynthesizedClaim:  synthesized,
		UserClaims:        workspace.Spec.ResourceClaims,
	})
	if err != nil {
		return PlannedWorkspaceGPU{}, reconcilex.PermanentRejection(ReasonDRAPlanInvalid, err.Error())
	}

	return PlannedWorkspaceGPU{
		PodPlan:         podPlan,
		DesiredTemplate: desiredTemplate,
	}, nil
}

func buildWorkspaceGPUTemplate(
	workspace *workspacesv1alpha1.Workspace,
	draCfg managerconfig.GPUDRAConfig,
) (*resourcev1.ResourceClaimTemplate, error) {
	if draCfg.DeviceClassName == "" {
		return nil, reconcilex.PermanentRejection(
			ReasonDRAPlanInvalid,
			"gpu.mode is DRA but neither spec.gpu.deviceClassName nor manager gpu.dra.deviceClassName is set",
		)
	}

	var cores *int64
	if workspace.Spec.GPU.Cores != nil {
		cores = ptr.To(int64(*workspace.Spec.GPU.Cores))
	}

	ownerRef := metav1.NewControllerRef(workspace, workspacesv1alpha1.SchemeGroupVersion.WithKind("Workspace"))

	tmpl, err := resourceclaim.BuildGPUTemplate(resourceclaim.GPUTemplateSpec{
		Namespace: workspace.Namespace,
		OwnerName: workspace.Name,
		OwnerRef:  *ownerRef,
		Request: resourceclaim.GPURequest{
			DeviceClassName:   draCfg.DeviceClassName,
			Count:             int64(workspace.Spec.GPU.Count),
			Memory:            workspace.Spec.GPU.Memory,
			MemoryCapacityKey: draCfg.MemoryCapacityKey,
			Cores:             cores,
			CoresCapacityKey:  draCfg.CoresCapacityKey,
		},
		Labels: map[string]string{
			WorkspaceManagedByLabel: workspace.Name,
		},
	})
	if err != nil {
		return nil, reconcilex.PermanentRejection(ReasonDRAPlanInvalid, err.Error())
	}

	return tmpl, nil
}

func CheckGPUTemplateOwnership(
	existing *resourcev1.ResourceClaimTemplate,
	workspace *workspacesv1alpha1.Workspace,
) error {
	if !metav1.IsControlledBy(existing, workspace) {
		return reconcilex.PermanentRejection(
			ReasonDRATemplateFailed,
			fmt.Sprintf("ResourceClaimTemplate %s exists but is not owned by Workspace %s", existing.Name, workspace.Name),
		)
	}

	if !existing.DeletionTimestamp.IsZero() {
		return reconcilex.RetryableRejection(
			ReasonDRATemplateFailed,
			fmt.Sprintf("ResourceClaimTemplate %s is terminating", existing.Name),
			DefaultDependencyRequeue,
		)
	}

	return nil
}

// ResolveResources returns spec.resources with spec.gpu added to both the
// requests and the limits under names. Without spec.gpu it returns
// spec.resources unchanged, so the runtime topology hash stays the same.
func ResolveResources(spec workspacesv1alpha1.WorkspaceSpec, names GPUResourceNames) corev1.ResourceRequirements {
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

	if gpu.Cores != nil && *gpu.Cores > 0 {
		added[names.Cores] = *resource.NewQuantity(int64(*gpu.Cores), resource.DecimalSI)
	}

	return added
}
