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

package devices

import (
	"fmt"

	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/objects/configs/runtimedefinition"
	"github.com/nekomeowww/rc/pkg/k8s/resourceclaim"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

const (
	reasonDRAPlanInvalid = "DRAPlanInvalid"
	DeviceGPUClaimName   = "rc-gpu"
)

// planResources plans the Device Pod's resources and GPU claims. gpuMode is
// the GPU Feature mode the resolver decided; manager config supplies the GPU
// path and its settings, never the mode.
func planResources(in managerconfig.DeviceInput, cfg *managerconfig.ResolvedDeviceConfig, gpuMode runtimedef.GPUMode) (resourceclaim.PodPlan, *resourcev1.ResourceClaimTemplate, error) {
	gpu := cfg.GPU.ToPtr()
	if gpu != nil && gpu.Count > 0 && cfg.GPUConfig != nil {
		err := runtimedefinition.CheckGPUModeServed(cfg.GPUConfig, gpuMode)
		if err != nil {
			return resourceclaim.PodPlan{}, nil, reject(runtimedefinition.ReasonGPUModeUnserved, err.Error())
		}
	}

	input := resourceclaim.PodPlanInput{
		BaseResources: cfg.Resources,
		UserClaims:    cfg.Claims,
	}

	var tmpl *resourcev1.ResourceClaimTemplate
	switch {
	case gpu == nil || gpu.Count == 0 || cfg.GPUConfig == nil:
	// Only the supplied resources and claims apply.
	case cfg.GPUConfig.Mode == managerconfig.GPUModeDRA:
		var err error

		tmpl, err = buildGPUTemplate(in, gpu, *cfg.GPUConfig.DRA)
		if err != nil {
			return resourceclaim.PodPlan{}, nil, err
		}
		if tmpl != nil {
			input.SynthesizedClaim = &corev1.PodResourceClaim{
				Name:                      DeviceGPUClaimName,
				ResourceClaimTemplateName: new(tmpl.Name),
			}
		}
	default:
		input.ExtendedResources = extendedGPUResources(gpu, *cfg.GPUConfig)
	}

	plan, err := resourceclaim.PlanForPod(input)
	if err != nil {
		return resourceclaim.PodPlan{}, nil, reject(ReasonInvalidDriverConfig, fmt.Sprintf("plan DRA resource claims: %v", err))
	}

	return plan, tmpl, nil
}

func buildGPUTemplate(in managerconfig.DeviceInput, gpu *devicesv1alpha1.DeviceGPU, dra managerconfig.GPUDRAConfig) (*resourcev1.ResourceClaimTemplate, error) {
	if dra.DeviceClassName == "" {
		return nil, reject(
			reasonDRAPlanInvalid,
			"gpu.mode is DRA but neither spec.gpu.deviceClassName nor manager gpu.dra.deviceClassName is set",
		)
	}

	var target *metav1.ObjectMeta

	kind, label := "Device", LabelDeviceName
	if in.WarmPool != nil {
		target = &in.WarmPool.ObjectMeta
		kind, label = kindDeviceWarmPool, LabelWarmPoolName
	} else {
		target = &in.Device.ObjectMeta
	}
	if target.Namespace == "" || target.Name == "" {
		return nil, nil
	}

	// DeviceGPU uses a scalar, so zero still means no cores request.
	var cores *int64
	if gpu.Cores > 0 {
		cores = new(int64(gpu.Cores))
	}

	tmpl, err := resourceclaim.BuildGPUTemplate(resourceclaim.GPUTemplateSpec{
		Namespace: target.Namespace,
		OwnerName: target.Name,
		OwnerRef:  *metav1.NewControllerRef(target, devicesv1alpha1.SchemeGroupVersion.WithKind(kind)),
		Request: resourceclaim.GPURequest{
			DeviceClassName:   dra.DeviceClassName,
			Count:             int64(gpu.Count),
			Memory:            gpu.Memory,
			MemoryCapacityKey: dra.MemoryCapacityKey,
			Cores:             cores,
			CoresCapacityKey:  dra.CoresCapacityKey,
		},
		Labels: map[string]string{label: target.Name},
	})
	if err != nil {
		return nil, reject(reasonDRAPlanInvalid, err.Error())
	}

	return tmpl, nil
}

func extendedGPUResources(gpu *devicesv1alpha1.DeviceGPU, cfg managerconfig.GPUConfig) corev1.ResourceList {
	extended := make(corev1.ResourceList)
	extended[corev1.ResourceName(cfg.Resource)] = *resource.NewQuantity(int64(gpu.Count), resource.DecimalSI)

	if gpu.Memory != nil && !gpu.Memory.IsZero() {
		extended[corev1.ResourceName(cfg.MemoryResource)] = gpu.Memory.DeepCopy()
	}

	if gpu.Cores > 0 {
		extended[corev1.ResourceName(cfg.CoresResource)] = *resource.NewQuantity(int64(gpu.Cores), resource.DecimalSI)
	}

	return extended
}
