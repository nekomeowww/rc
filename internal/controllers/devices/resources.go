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
	"cmp"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/resourceclaim"
)

const (
	reasonDRAPlanInvalid = "DRAPlanInvalid"
	deviceGPUClaimName   = "rc-gpu"
)

func (in planInput) planResources(gpu *devicesv1alpha1.DeviceGPU, claims []corev1.PodResourceClaim) (resourceclaim.PodPlan, *resourcev1.ResourceClaimTemplate, error) {
	defaults := in.Definition.Spec.Defaults
	input := resourceclaim.PodPlanInput{
		BaseResources: defaults.Resources,
		UserClaims:    claims,
	}
	if len(in.Spec.Resources.Requests) > 0 || len(in.Spec.Resources.Limits) > 0 {
		input.BaseResources = in.Spec.Resources
	}

	var tmpl *resourcev1.ResourceClaimTemplate
	switch {
	case gpu == nil || gpu.Count == 0 || in.Manager == nil:
	// Only the supplied resources and claims apply.
	case in.Manager.Config.GPU.Mode == managerconfig.GPUModeDRA:
		var err error

		tmpl, err = in.buildGPUTemplate(gpu, ptr.Deref(in.Manager.Config.GPU.DRA, managerconfig.GPUDRAConfig{}))
		if err != nil {
			return resourceclaim.PodPlan{}, nil, err
		}
		if tmpl != nil {
			input.SynthesizedClaim = &corev1.PodResourceClaim{
				Name:                      deviceGPUClaimName,
				ResourceClaimTemplateName: new(tmpl.Name),
			}
		}
	default:
		input.ExtendedResources = extendedGPUResources(gpu, in.Manager.Config.GPU)
	}

	plan, err := resourceclaim.PlanForPod(input)
	if err != nil {
		return resourceclaim.PodPlan{}, nil, reconcilex.PermanentRejection(reasonInvalidDriverConfig, fmt.Sprintf("plan DRA resource claims: %v", err))
	}

	return plan, tmpl, nil
}

func (in planInput) buildGPUTemplate(gpu *devicesv1alpha1.DeviceGPU, defaults managerconfig.GPUDRAConfig) (*resourcev1.ResourceClaimTemplate, error) {
	deviceClass := cmp.Or(strings.TrimSpace(gpu.DeviceClassName), strings.TrimSpace(defaults.DeviceClassName))
	if deviceClass == "" {
		return nil, reconcilex.PermanentRejection(
			reasonDRAPlanInvalid,
			"gpu.mode is DRA but neither spec.gpu.deviceClassName nor manager gpu.dra.deviceClassName is set",
		)
	}

	if in.Target.Namespace == "" || in.Target.Name == "" {
		return nil, nil
	}

	kind, label := "Device", labelDeviceName
	if in.Pool {
		kind, label = "DeviceWarmPool", labelWarmPoolName
	}

	tmpl, err := resourceclaim.BuildGPUTemplate(resourceclaim.GPUTemplateSpec{
		Namespace: in.Target.Namespace,
		OwnerName: in.Target.Name,
		OwnerRef:  *metav1.NewControllerRef(&in.Target, devicesv1alpha1.SchemeGroupVersion.WithKind(kind)),
		Request: resourceclaim.GPURequest{
			DeviceClassName:   deviceClass,
			Count:             int64(gpu.Count),
			Memory:            gpu.Memory,
			MemoryCapacityKey: defaults.MemoryCapacityKey,
			Cores:             int64(gpu.Cores),
			CoresCapacityKey:  defaults.CoresCapacityKey,
		},
		Labels: map[string]string{label: in.Target.Name},
	})
	if err != nil {
		return nil, reconcilex.PermanentRejection(reasonDRAPlanInvalid, err.Error())
	}

	return tmpl, nil
}

func extendedGPUResources(gpu *devicesv1alpha1.DeviceGPU, cfg managerconfig.GPUConfig) corev1.ResourceList {
	extended := make(corev1.ResourceList)
	countRes := corev1.ResourceName(cmp.Or(cfg.Resource, managerconfig.DefaultGPUResource))

	extended[countRes] = *resource.NewQuantity(int64(gpu.Count), resource.DecimalSI)

	if gpu.Memory != nil && !gpu.Memory.IsZero() {
		memRes := corev1.ResourceName(cmp.Or(cfg.MemoryResource, managerconfig.DefaultGPUMemoryResource))

		extended[memRes] = gpu.Memory.DeepCopy()
	}

	if gpu.Cores > 0 {
		coresRes := corev1.ResourceName(cmp.Or(cfg.CoresResource, managerconfig.DefaultGPUCoresResource))

		extended[coresRes] = *resource.NewQuantity(int64(gpu.Cores), resource.DecimalSI)
	}

	return extended
}
