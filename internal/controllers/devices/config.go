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
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/pkg/cfval"
)

type source string

const (
	builtin    source = "builtin"
	definition source = "deviceDefinition"
	requested  source = "resourceSpec"
)

type resolvedDefaults struct {
	size         cfval.Resolution[source, resource.Quantity]
	class        cfval.Resolution[source, string]
	mode         cfval.Resolution[source, corev1.PersistentVolumeMode]
	runtimeClass cfval.Resolution[source, string]
	gpu          cfval.Resolution[source, devicesv1alpha1.DeviceGPU]
	idleTimeout  cfval.Resolution[source, metav1.Duration]
}

func defaults() devicesv1alpha1.DeviceRuntimeDefaults {
	return devicesv1alpha1.DeviceRuntimeDefaults{StorageSize: new(resource.MustParse("10Gi"))}
}

// Device and DeviceWarmPool share these replacement fields, low to high.
// Pod requirements and ordered collections have separate merge rules.
func resolveDefaults(base *devicesv1alpha1.DeviceRuntimeDefaults, spec *devicesv1alpha1.DeviceSpec) resolvedDefaults {
	type layer = devicesv1alpha1.DeviceRuntimeDefaults

	storage := ptr.Deref(spec.Storage, devicesv1alpha1.DeviceStorageSpec{})
	layers := cfval.Layers[source, *layer]{
		{Source: builtin, Data: new(defaults())},
		{Source: definition, Data: base},
		{
			Source: requested,
			Data: &layer{
				StorageSize:      storage.Size,
				StorageClassName: storage.StorageClassName,
				VolumeMode:       storage.VolumeMode,
				RuntimeClassName: spec.RuntimeClassName,
				GPU:              spec.GPU,
				IdleTimeout:      spec.IdleTimeout,
			},
		},
	}

	return resolvedDefaults{
		size:         layers.ResolvePtr(func(s *layer) *resource.Quantity { return s.StorageSize }),
		class:        layers.ResolvePtr(func(s *layer) *string { return s.StorageClassName }),
		mode:         layers.ResolvePtr(func(s *layer) *corev1.PersistentVolumeMode { return s.VolumeMode }),
		runtimeClass: layers.ResolvePtr(func(s *layer) *string { return s.RuntimeClassName }),
		gpu:          layers.ResolvePtr(func(s *layer) *devicesv1alpha1.DeviceGPU { return s.GPU }),
		idleTimeout:  layers.ResolvePtr(func(s *layer) *metav1.Duration { return s.IdleTimeout }),
	}
}
