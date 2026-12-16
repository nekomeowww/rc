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
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/validation"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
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
		Count:  "nvidia.com/gpu",
		Memory: "nvidia.com/gpumem",
		Cores:  "nvidia.com/gpucores",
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

// workspaceResources returns spec.resources with spec.gpu added to both the
// requests and the limits under names. Without spec.gpu it returns
// spec.resources unchanged, so the runtime topology hash stays the same.
func workspaceResources(spec workspacesv1alpha1.WorkspaceSpec, names GPUResourceNames) corev1.ResourceRequirements {
	return workspaceResourcesForMode(spec, names, "")
}

func workspaceResourcesForMode(spec workspacesv1alpha1.WorkspaceSpec, names GPUResourceNames, gpuMode string) corev1.ResourceRequirements {
	if gpuMode == "dra" {
		return spec.Resources
	}

	gpu := spec.GPU
	if gpu == nil {
		return spec.Resources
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

	resources := *spec.Resources.DeepCopy()
	if resources.Requests == nil {
		resources.Requests = corev1.ResourceList{}
	}

	if resources.Limits == nil {
		resources.Limits = corev1.ResourceList{}
	}

	for name, quantity := range added {
		resources.Requests[name] = quantity.DeepCopy()
		resources.Limits[name] = quantity.DeepCopy()
	}

	return resources
}
