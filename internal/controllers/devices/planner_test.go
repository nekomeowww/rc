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
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/utils/ptr"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/internal/deviceclient"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

func TestPlanDeviceRuntime(t *testing.T) {
	t.Parallel()

	t.Run("warm compatibility follows effective placement rather than the matching rule name", func(t *testing.T) {
		t.Parallel()

		def := sampleDeviceDefinition()
		def.Spec.Defaults.RuntimeClassName = new("simulator")
		in := managerconfig.DeviceInput{
			Device:     new(devicesv1alpha1.Device),
			Definition: def,
			RuntimeDefinitions: []configsv1alpha1.RuntimeDefinition{
				{
					Name: "placement",
					Spec: configsv1alpha1.RuntimeDefinitionSpec{
						Match: configsv1alpha1.RuntimeDefinitionMatch{When: `"tier" in labels && labels["tier"] == "fast"`},
						Pod:   &runtimedef.PodRequirements{NodeSelector: map[string]string{"tier": "fast"}},
					},
				},
			},
		}
		base, err := planDeviceRuntime(nil, in)
		require.NoError(t, err)

		in.Device.Labels = map[string]string{"tier": "fast"}
		fast, err := planDeviceRuntime(nil, in)
		require.NoError(t, err)
		assert.NotEqual(t, base.PoolKeyDigest, fast.PoolKeyDigest)

		in.RuntimeDefinitions[0].Name = "renamed"
		equivalent, err := planDeviceRuntime(nil, in)
		require.NoError(t, err)
		assert.Equal(t, fast.PoolKeyDigest, equivalent.PoolKeyDigest)
	})

	// ROOT CAUSE:
	// The warm key hashed the raw GPU request, so changing an inherited DRA
	// class could leave an incompatible Pod eligible for adoption. Fingerprint
	// the generated template spec independently of the owning object.
	t.Run("warm compatibility follows the resolved GPU class across different owners", func(t *testing.T) {
		t.Parallel()

		cfg := managerconfig.ManagerConfig{
			GPU: managerconfig.GPUConfig{
				Mode: managerconfig.GPUModeDRA,
				DRA:  &managerconfig.GPUDRAConfig{DeviceClassName: "first.example.com"},
			},
		}
		store, err := managerconfig.NewStore(cfg, nil, "")
		require.NoError(t, err)

		pool := &devicesv1alpha1.DeviceWarmPool{
			Name:      testWarmPoolName,
			Namespace: testNamespace,
			Spec:      devicesv1alpha1.DeviceWarmPoolSpec{GPU: &devicesv1alpha1.DeviceGPU{Count: 1}},
		}
		in := managerconfig.DeviceInput{Definition: sampleDeviceDefinition(), WarmPool: pool}
		warm, err := planDeviceRuntime(store.Current(), in)
		require.NoError(t, err)
		require.NotNil(t, warm.DesiredGPUTemplate)

		in.WarmPool = nil
		in.Device = &devicesv1alpha1.Device{
			Name:      testDeviceFast,
			Namespace: testNamespace,
			Spec:      devicesv1alpha1.DeviceSpec{GPU: pool.Spec.GPU},
		}
		device, err := planDeviceRuntime(store.Current(), in)
		require.NoError(t, err)
		require.NotNil(t, device.DesiredGPUTemplate)
		assert.NotEqual(t, warm.DesiredGPUTemplate.Name, device.DesiredGPUTemplate.Name)
		assert.Equal(t, warm.PoolKeyDigest, device.PoolKeyDigest)

		cfg.GPU.DRA = &managerconfig.GPUDRAConfig{DeviceClassName: "second.example.com"}
		store, err = managerconfig.NewStore(cfg, nil, "")
		require.NoError(t, err)

		changed, err := planDeviceRuntime(store.Current(), in)
		require.NoError(t, err)
		assert.NotEqual(t, warm.PoolKeyDigest, changed.PoolKeyDigest)
	})

	t.Run("rejects missing DeviceDefinition", func(t *testing.T) {
		t.Parallel()

		_, err := planDeviceRuntime(nil, managerconfig.DeviceInput{})
		require.Error(t, err)

		condErr, ok := errors.AsType[*reconcilex.ConditionError](err)
		require.True(t, ok)
		assert.Equal(t, reasonDefinitionNotFound, condErr.Reason)
	})

	t.Run("rejects cross-driver override with DriverMismatch", func(t *testing.T) {
		t.Parallel()

		def := sampleDeviceDefinition()
		_, err := planDeviceRuntime(nil, managerconfig.DeviceInput{
			Definition: def,
			Device: &devicesv1alpha1.Device{
				Spec: devicesv1alpha1.DeviceSpec{
					DriverOverride: &devicedef.DriverConfig{
						Android: &devicedef.AndroidDriverConfig{
							ADBPort: 5555,
						},
					},
				},
			},
		})
		require.Error(t, err)

		condErr, ok := errors.AsType[*reconcilex.ConditionError](err)
		require.True(t, ok)
		assert.Equal(t, reasonDriverMismatch, condErr.Reason)
	})

	t.Run("rejects duplicate endpoint port and reserved internal port", func(t *testing.T) {
		t.Parallel()

		def := sampleDeviceDefinition()
		_, err := planDeviceRuntime(nil, managerconfig.DeviceInput{
			Definition: def,
			Device: &devicesv1alpha1.Device{
				Spec: devicesv1alpha1.DeviceSpec{
					Endpoints: []devicedef.EndpointSpec{
						{
							Name:      "dup-stream",
							Protocol:  devicedef.EndpointProtocolStream,
							Transport: devicedef.EndpointTransportWebSocket,
							Port:      7380,
						},
					},
				},
			},
		})
		require.Error(t, err)

		condErr, ok := errors.AsType[*reconcilex.ConditionError](err)
		require.True(t, ok)
		assert.Equal(t, reasonInvalidDriverConfig, condErr.Reason)
	})

	t.Run("does not reject existing PVC on default VolumeMode drift", func(t *testing.T) {
		t.Parallel()

		def := sampleDeviceDefinition()
		blockMode := corev1.PersistentVolumeBlock
		def.Spec.Defaults.VolumeMode = &blockMode

		def.Spec.Defaults.RuntimeClassName = new("sysbox-runc")
		rtDef := runtimedef.ResolveDefault(*def.Spec.Defaults.RuntimeClassName)
		require.False(t, rtDef.SupportsVolumeMode(corev1.PersistentVolumeBlock))

		// New Device without an existing PVC must be rejected.
		_, err := planDeviceRuntime(nil, managerconfig.DeviceInput{
			Definition: def,
			Device:     new(devicesv1alpha1.Device),
		})
		require.Error(t, err)
		condErr, ok := errors.AsType[*reconcilex.ConditionError](err)
		require.True(t, ok)
		assert.Equal(t, reasonUnsupportedVolumeMode, condErr.Reason)

		// Existing Device with an already-provisioned PVC tolerates default drift.
		plan, err := planDeviceRuntime(nil, managerconfig.DeviceInput{
			Definition: def,
			Device: &devicesv1alpha1.Device{
				Status: devicesv1alpha1.DeviceStatus{StateVolumeClaimName: "existing"},
			},
		})
		require.NoError(t, err)
		require.NotNil(t, plan)

		// Explicit Device.spec.storage.volumeMode is still rejected.
		_, err = planDeviceRuntime(nil, managerconfig.DeviceInput{
			Definition: def,
			Device: &devicesv1alpha1.Device{
				Status: devicesv1alpha1.DeviceStatus{StateVolumeClaimName: "existing"},
				Spec: devicesv1alpha1.DeviceSpec{
					Storage: &devicesv1alpha1.DeviceStorageSpec{
						VolumeMode: &blockMode,
					},
				},
			},
		})
		require.Error(t, err)
	})
}

func TestNamingHelpers(t *testing.T) {
	t.Parallel()

	t.Run("keeps all Kubernetes object and volume names within 63-char DNS-1123 label limit", func(t *testing.T) {
		t.Parallel()

		longA := strings.Repeat("a", 70) + "-one"
		longB := strings.Repeat("a", 70) + "-two"

		for _, pair := range [][2]string{
			{devicePodName(longA), devicePodName(longB)},
			{deviceServiceName(longA), deviceServiceName(longB)},
			{deviceTokenSecretName(longA), deviceTokenSecretName(longB)},
			{deviceInternalTokenSecretName(longA), deviceInternalTokenSecretName(longB)},
			{deviceStatePVCName(longA), deviceStatePVCName(longB)},
			{workspaceDevicesSecretName(longA), workspaceDevicesSecretName(longB)},
			{assetVolumeName(longA), assetVolumeName(longB)},
			{warmReplicaPodName(longA, "abcd1234"), warmReplicaPodName(longB, "abcd1234")},
			{warmReplicaPVCName(longA, "abcd1234"), warmReplicaPVCName(longB, "abcd1234")},
			{warmReplicaTokenSecretName(longA, "abcd1234"), warmReplicaTokenSecretName(longB, "abcd1234")},
		} {
			assert.LessOrEqual(t, len(pair[0]), validation.DNS1123LabelMaxLength)
			assert.LessOrEqual(t, len(pair[1]), validation.DNS1123LabelMaxLength)
			assert.Empty(t, validation.IsDNS1123Label(pair[0]), "invalid DNS-1123 label %q", pair[0])
			assert.Empty(t, validation.IsDNS1123Label(pair[1]), "invalid DNS-1123 label %q", pair[1])
			assert.NotEqual(t, pair[0], pair[1], "distinct long names must not collide")
		}
	})

	t.Run("formatPortName stays within 15 chars and avoids prefix collisions", func(t *testing.T) {
		t.Parallel()

		short := formatPortName("stream")
		assert.Equal(t, "p-stream", short)
		assert.Empty(t, validation.IsValidPortName(short))

		longA := formatPortName("very-long-endpoint-name-alpha")
		longB := formatPortName("very-long-endpoint-name-beta")

		assert.LessOrEqual(t, len(longA), maxPortNameLength)
		assert.LessOrEqual(t, len(longB), maxPortNameLength)
		assert.Empty(t, validation.IsValidPortName(longA))
		assert.Empty(t, validation.IsValidPortName(longB))
		assert.NotEqual(t, longA, longB)
		assert.Equal(t, longA, formatPortName("very-long-endpoint-name-alpha"))
	})
}

func TestBuildDevicePod(t *testing.T) {
	t.Parallel()

	t.Run("builds Device Pod with podspec including ports, envFrom, assets, and sidecars", func(t *testing.T) {
		t.Parallel()

		def := sampleDeviceDefinition()
		plan, err := planDeviceRuntime(nil, managerconfig.DeviceInput{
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

		pod, err := buildDevicePod(
			testNamespace,
			"rc-device-test",
			"rc-device-test-state",
			"rc-device-test-internal-token",
			"rc-device-test-token",
			plan,
			map[string]string{
				labelDeviceName: "test",
			},
			map[string]string{
				annotationPoolKeyDigest: plan.PoolKeyDigest,
			},
			true,
		)
		require.NoError(t, err)

		require.Len(t, pod.Spec.Containers, 2)
		main := pod.Spec.Containers[0]
		assert.Equal(t, deviceRuntimeContainerName, main.Name)
		require.Len(t, main.Ports, 4)
		assert.Equal(t, int32(deviceclient.DefaultInternalLifecyclePort), main.Ports[0].ContainerPort)
		assert.Equal(t, int32(defaultHardwarePort), main.Ports[1].ContainerPort)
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
		plan, err := planDeviceRuntime(store.Current(), managerconfig.DeviceInput{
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

		pod, err := buildDevicePod(
			testNamespace,
			"rc-device-ios-dev",
			"rc-device-ios-dev-state",
			"rc-device-ios-dev-internal-token",
			"rc-device-ios-dev-token",
			plan,
			map[string]string{
				labelDeviceName: deviceOwnerName,
			},
			nil,
			false,
		)
		require.NoError(t, err)

		require.Len(t, pod.Spec.ResourceClaims, 1)
		assert.Equal(t, deviceGPUClaimName, pod.Spec.ResourceClaims[0].Name)
		require.NotNil(t, pod.Spec.ResourceClaims[0].ResourceClaimTemplateName)
		assert.Equal(t, plan.DesiredGPUTemplate.Name, *pod.Spec.ResourceClaims[0].ResourceClaimTemplateName)

		main := pod.Spec.Containers[0]
		assert.Contains(t, main.Command, rcKubeMountPath+"/rc-kube")
		assert.Contains(t, main.Command, "serve-device")
		assert.Contains(t, main.Command, "--token-file")
		assert.Contains(t, main.Command, "--foldable")

		var hasRCKubeVol bool
		for _, vol := range pod.Spec.Volumes {
			if vol.Name == rcKubeVolumeName && vol.Image != nil && vol.Image.Reference == "registry.example.com/rc/rc-kube:latest" {
				hasRCKubeVol = true
			}
		}

		assert.True(t, hasRCKubeVol, "expected rc-kube-bin OCI ImageVolume to be attached")
	})
}

func TestDeviceDefaults(t *testing.T) {
	t.Parallel()

	def := sampleDeviceDefinition()
	def.Spec.Defaults = devicesv1alpha1.DeviceRuntimeDefaults{}
	in := managerconfig.DeviceInput{Device: new(devicesv1alpha1.Device), Definition: def, StaticRCKubeImage: "example/static"}
	plan, err := planDeviceRuntime(nil, in)
	require.NoError(t, err)
	assert.Equal(t, "10Gi", plan.StorageSize.ToPtr().String())
	assert.Equal(t, "example/static", plan.RCKubeImage)
	assert.Equal(t, def.Spec.Image, plan.Image)
	assert.Nil(t, plan.VolumeMode.ToPtr())

	snapshot := new(managerconfig.Snapshot)
	snapshot.Config.Runtime.RCKubeImage = "example/manager"

	def.Spec.Defaults.StorageSize = new(resource.MustParse("12Gi"))
	def.Spec.Defaults.RuntimeClassName = new("sysbox-runc")
	plan, err = planDeviceRuntime(snapshot, in)
	require.NoError(t, err)
	assert.Equal(t, "12Gi", plan.StorageSize.ToPtr().String())
	assert.Equal(t, "example/manager", plan.RCKubeImage)
	assert.Equal(t, "sysbox-runc", plan.RuntimeClassName.ToValue())
	assert.False(t, plan.RuntimeDef.SupportsVolumeMode(corev1.PersistentVolumeBlock))

	in.Device.Spec.Storage = &devicesv1alpha1.DeviceStorageSpec{Size: new(resource.MustParse("15Gi"))}
	in.Device.Spec.RuntimeClassName = new("")
	in.Device.Spec.Image = "example/custom"
	plan, err = planDeviceRuntime(snapshot, in)
	require.NoError(t, err)
	assert.Equal(t, "15Gi", plan.StorageSize.ToPtr().String())
	assert.Empty(t, plan.RuntimeClassName.ToValue())
	assert.True(t, plan.RuntimeDef.SupportsVolumeMode(corev1.PersistentVolumeBlock))
	assert.Equal(t, "example/custom", plan.Image)
}

// ROOT CAUSE:
//
// The pool key is persisted on warm Pods. Grouping the storage fields or
// serializing resolution sources changes its JSON, invalidating compatible Pods.
// Pin the digest produced by the previous planner for the same definition.
func TestDevicePoolKey(t *testing.T) {
	t.Parallel()

	plan, err := planDeviceRuntime(nil, managerconfig.DeviceInput{
		Definition: sampleDeviceDefinition(),
		WarmPool:   new(devicesv1alpha1.DeviceWarmPool),
	})
	require.NoError(t, err)
	assert.Equal(t, "b00ddcfcdbb7c321449e2f84fcef365d524d21769728584a3fe88c9ef80e4275", plan.PoolKeyDigest)
}
