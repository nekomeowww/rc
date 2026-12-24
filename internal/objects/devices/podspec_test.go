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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/utils/ptr"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/internal/datad/grpc/clients/devicesv1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

func TestBuildDevicePod(t *testing.T) {
	t.Parallel()

	t.Run("builds Device Pod with podspec including ports, envFrom, assets, and sidecars", func(t *testing.T) {
		t.Parallel()

		def := sampleDeviceDefinition()
		plan, err := PlanRuntime(nil, managerconfig.DeviceInput{
			Definition: def,
			Device: &devicesv1alpha1.Device{
				Spec: devicesv1alpha1.DeviceSpec{
					EnvFrom: []corev1.EnvFromSource{
						{
							SecretRef: &corev1.SecretEnvSource{
								Name: "extra-env",
							},
						},
					},
					Sidecars: []corev1.Container{
						{
							Name:  "sidecar",
							Image: "registry.example.com/sidecar:v1",
						},
					},
					Pod: &runtimedef.PodRequirements{
						HostUsers: ptr.To(false),
						NodeSelector: map[string]string{
							"pool": "devices",
						},
					},
				},
			},
		})
		require.NoError(t, err)

		pod, err := BuildPod(
			testNamespace,
			"rc-device-test",
			"rc-device-test-state",
			"rc-device-test-internal-token",
			"rc-device-test-token",
			plan,
			map[string]string{
				LabelDeviceName: "test",
			},
			map[string]string{
				AnnotationPoolKeyDigest: plan.PoolKeyDigest,
			},
			true,
		)
		require.NoError(t, err)

		require.Len(t, pod.Spec.Containers, 2)
		main := pod.Spec.Containers[0]
		assert.Equal(t, DeviceRuntimeContainerName, main.Name)
		require.Len(t, main.Ports, 4)
		assert.Equal(t, int32(devicesv1.DefaultInternalLifecyclePort), main.Ports[0].ContainerPort)
		assert.Equal(t, int32(DefaultHardwarePort), main.Ports[1].ContainerPort)
		require.Len(t, main.EnvFrom, 1)
		assert.Equal(t, "extra-env", main.EnvFrom[0].SecretRef.Name)
		require.NotNil(t, main.SecurityContext)
		assert.True(t, *main.SecurityContext.RunAsNonRoot)
		assert.Equal(t, "sidecar", pod.Spec.Containers[1].Name)
		require.NotNil(t, pod.Spec.HostUsers)
		assert.False(t, *pod.Spec.HostUsers)
		assert.Equal(t, "devices", pod.Spec.NodeSelector["pool"])
	})

	// ROOT CAUSE:
	//
	// planDeviceRuntime previously stored spec.gpu without translating it into
	// a DRA ResourceClaimTemplate, omitted rc-kube ImageVolume injection, and
	// ignored DeviceDefinition.spec.defaults.imagePullSecrets.
	//
	// Verify all three are synthesized into the planned PodSpec.
	t.Run("synthesizes DRA GPU template, injects rc-kube ImageVolume, and merges imagePullSecrets", func(t *testing.T) {
		t.Parallel()

		const (
			sharedPullSecret = "shared-pull"
			deviceOwnerName  = "ios-dev"
		)

		def := sampleDeviceDefinition()
		def.Spec.FormFactor.Foldable = true
		def.Spec.Defaults.GPU = &devicesv1alpha1.DeviceGPU{
			Count:  1,
			Memory: ptr.To(resource.MustParse("3Gi")),
		}
		def.Spec.Defaults.ImagePullSecrets = []corev1.LocalObjectReference{
			{Name: "registry-default"},
			{Name: sharedPullSecret},
		}

		store, err := managerconfig.NewStore(managerconfig.ManagerConfig{
			GPU: managerconfig.GPUConfig{
				Mode: managerconfig.GPUModeDRA,
				DRA: &managerconfig.GPUDRAConfig{
					DeviceClassName:   "gpu.example.com",
					MemoryCapacityKey: "memory",
					CoresCapacityKey:  "cores",
				},
			},
			Runtime: managerconfig.RuntimeConfig{RCKubeImage: "registry.example.com/rc/rc-kube:latest"},
		}, nil, "")
		require.NoError(t, err)
		plan, err := PlanRuntime(store.Current(), managerconfig.DeviceInput{
			Definition: def,
			Device: &devicesv1alpha1.Device{
				Namespace: testNamespace,
				Name:      deviceOwnerName,
				UID:       "12345",
				Spec: devicesv1alpha1.DeviceSpec{
					ImagePullSecrets: []corev1.LocalObjectReference{
						{Name: sharedPullSecret},
						{Name: "device-override"},
					},
				},
			},
		})
		require.NoError(t, err)
		require.NotNil(t, plan.DesiredGPUTemplate)
		capacity := plan.DesiredGPUTemplate.Spec.Spec.Devices.Requests[0].Exactly.Capacity
		require.NotNil(t, capacity)
		_, hasCores := capacity.Requests["cores"]
		assert.False(t, hasCores)
		assert.Equal(t, []corev1.LocalObjectReference{
			{Name: "registry-default"},
			{Name: sharedPullSecret},
			{Name: "device-override"},
		}, plan.ImagePullSecrets)

		pod, err := BuildPod(
			testNamespace,
			"rc-device-ios-dev",
			"rc-device-ios-dev-state",
			"rc-device-ios-dev-internal-token",
			"rc-device-ios-dev-token",
			plan,
			map[string]string{
				LabelDeviceName: deviceOwnerName,
			},
			nil,
			false,
		)
		require.NoError(t, err)

		require.Len(t, pod.Spec.ResourceClaims, 1)
		assert.Equal(t, DeviceGPUClaimName, pod.Spec.ResourceClaims[0].Name)
		require.NotNil(t, pod.Spec.ResourceClaims[0].ResourceClaimTemplateName)
		assert.Equal(t, plan.DesiredGPUTemplate.Name, *pod.Spec.ResourceClaims[0].ResourceClaimTemplateName)

		main := pod.Spec.Containers[0]
		assert.Contains(t, main.Command, RcKubeMountPath+"/rc-kube")
		assert.Contains(t, main.Command, "serve-device")
		assert.Contains(t, main.Command, "--token-file")
		assert.Contains(t, main.Command, "--foldable")
		assert.Contains(t, main.Command, "--auto-start")
		assert.Contains(t, main.Command, "--display-port")
		assert.Contains(t, main.Command, "7380")
		assert.Contains(t, main.Command, "--runtime-build")
		assert.Contains(t, main.Command, "24B91016s")

		// Verify explicit driver.x86Sim.model and runtimeBuild override spec.model and spec.os.build.
		planWithDriverFields := *plan
		x86Copy := *plan.Driver.X86Sim
		x86Copy.Model = "iPhone Duo"
		x86Copy.RuntimeBuild = "24C9999"
		planWithDriverFields.Driver.X86Sim = &x86Copy

		overridePod, overrideErr := BuildPod(
			testNamespace,
			"rc-device-ios-override",
			"rc-device-ios-override-state",
			"rc-device-ios-override-internal-token",
			"",
			&planWithDriverFields,
			nil,
			nil,
			true,
		)
		require.NoError(t, overrideErr)
		assert.Contains(t, overridePod.Spec.Containers[0].Command, "iPhone Duo")
		assert.Contains(t, overridePod.Spec.Containers[0].Command, "24C9999")
		assert.Contains(t, overridePod.Spec.Containers[0].Command, "--pause-when-ready")
		assert.NotContains(t, overridePod.Spec.Containers[0].Command, "--token-file")

		hwIdx := -1
		for i, arg := range overridePod.Spec.Containers[0].Command {
			if arg == "--hardware-listen" {
				hwIdx = i

				break
			}
		}

		require.GreaterOrEqual(t, hwIdx, 0)
		require.Less(t, hwIdx+1, len(overridePod.Spec.Containers[0].Command))
		assert.Empty(t, overridePod.Spec.Containers[0].Command[hwIdx+1])

		var hasRCKubeVol bool
		for _, vol := range pod.Spec.Volumes {
			if vol.Name == RcKubeVolumeName && vol.Image != nil && vol.Image.Reference == "registry.example.com/rc/rc-kube:latest" {
				hasRCKubeVol = true
			}
		}

		assert.True(t, hasRCKubeVol, "expected rc-kube-bin OCI ImageVolume to be attached")
	})
}
