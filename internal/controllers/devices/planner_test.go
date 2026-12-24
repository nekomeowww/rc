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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/utils/ptr"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/internal/datad/grpc/clients/devicesv1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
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
			RuntimeDefinitions: k8stest.AcceptRuntimeDefinitions([]configsv1alpha1.RuntimeDefinition{
				{
					Name: "placement",
					Spec: configsv1alpha1.RuntimeDefinitionSpec{
						Match: configsv1alpha1.RuntimeDefinitionMatch{When: `"tier" in labels && labels["tier"] == "fast"`},
						Pod:   &runtimedef.PodRequirements{NodeSelector: map[string]string{"tier": "fast"}},
					},
				},
			}...),
		}
		base, err := deviceobj.PlanRuntime(nil, in)
		require.NoError(t, err)

		in.Device.Labels = map[string]string{"tier": "fast"}
		fast, err := deviceobj.PlanRuntime(nil, in)
		require.NoError(t, err)
		assert.NotEqual(t, base.PoolKeyDigest, fast.PoolKeyDigest)

		in.RuntimeDefinitions[0].Name = "renamed"
		equivalent, err := deviceobj.PlanRuntime(nil, in)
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
		warm, err := deviceobj.PlanRuntime(store.Current(), in)
		require.NoError(t, err)
		require.NotNil(t, warm.DesiredGPUTemplate)

		in.WarmPool = nil
		in.Device = &devicesv1alpha1.Device{
			Name:      testDeviceFast,
			Namespace: testNamespace,
			Spec:      devicesv1alpha1.DeviceSpec{GPU: pool.Spec.GPU},
		}
		device, err := deviceobj.PlanRuntime(store.Current(), in)
		require.NoError(t, err)
		require.NotNil(t, device.DesiredGPUTemplate)
		assert.NotEqual(t, warm.DesiredGPUTemplate.Name, device.DesiredGPUTemplate.Name)
		assert.Equal(t, warm.PoolKeyDigest, device.PoolKeyDigest)

		cfg.GPU.DRA = &managerconfig.GPUDRAConfig{DeviceClassName: "second.example.com"}
		store, err = managerconfig.NewStore(cfg, nil, "")
		require.NoError(t, err)

		changed, err := deviceobj.PlanRuntime(store.Current(), in)
		require.NoError(t, err)
		assert.NotEqual(t, warm.PoolKeyDigest, changed.PoolKeyDigest)
	})

	t.Run("rejects missing DeviceDefinition", func(t *testing.T) {
		t.Parallel()

		_, err := deviceobj.PlanRuntime(nil, managerconfig.DeviceInput{})
		require.Error(t, err)

		condErr, ok := errors.AsType[*reconcilex.ConditionError](err)
		require.True(t, ok)
		assert.Equal(t, deviceobj.ReasonDefinitionNotFound, condErr.Reason)
	})

	t.Run("rejects cross-driver override with DriverMismatch", func(t *testing.T) {
		t.Parallel()

		def := sampleDeviceDefinition()
		_, err := deviceobj.PlanRuntime(nil, managerconfig.DeviceInput{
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
		assert.Equal(t, deviceobj.ReasonDriverMismatch, condErr.Reason)
	})

	t.Run("rejects duplicate endpoint port and reserved internal port", func(t *testing.T) {
		t.Parallel()

		def := sampleDeviceDefinition()
		_, err := deviceobj.PlanRuntime(nil, managerconfig.DeviceInput{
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
		assert.Equal(t, deviceobj.ReasonInvalidDriverConfig, condErr.Reason)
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
		_, err := deviceobj.PlanRuntime(nil, managerconfig.DeviceInput{
			Definition: def,
			Device:     new(devicesv1alpha1.Device),
		})
		require.Error(t, err)
		condErr, ok := errors.AsType[*reconcilex.ConditionError](err)
		require.True(t, ok)
		assert.Equal(t, deviceobj.ReasonUnsupportedVolumeMode, condErr.Reason)

		// Existing Device with an already-provisioned PVC tolerates default drift.
		plan, err := deviceobj.PlanRuntime(nil, managerconfig.DeviceInput{
			Definition: def,
			Device: &devicesv1alpha1.Device{
				Status: devicesv1alpha1.DeviceStatus{StateVolumeClaimName: "existing"},
			},
		})
		require.NoError(t, err)
		require.NotNil(t, plan)

		// Explicit Device.spec.storage.volumeMode is still rejected.
		_, err = deviceobj.PlanRuntime(nil, managerconfig.DeviceInput{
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

		explicitCondErr, ok := errors.AsType[*reconcilex.ConditionError](err)
		require.True(t, ok)
		assert.Equal(t, deviceobj.ReasonUnsupportedVolumeMode, explicitCondErr.Reason)
	})
}

func TestBuildDevicePod(t *testing.T) {
	t.Parallel()

	t.Run("builds Device Pod with podspec including ports, envFrom, assets, and sidecars", func(t *testing.T) {
		t.Parallel()

		def := sampleDeviceDefinition()
		plan, err := deviceobj.PlanRuntime(nil, managerconfig.DeviceInput{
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

		pod, err := deviceobj.BuildPod(
			testNamespace,
			"rc-device-test",
			"rc-device-test-state",
			"rc-device-test-internal-token",
			"rc-device-test-token",
			plan,
			map[string]string{
				deviceobj.LabelDeviceName: "test",
			},
			map[string]string{
				annotationPoolKeyDigest: plan.PoolKeyDigest,
			},
			true,
		)
		require.NoError(t, err)

		require.Len(t, pod.Spec.Containers, 2)
		main := pod.Spec.Containers[0]
		assert.Equal(t, deviceobj.DeviceRuntimeContainerName, main.Name)
		require.Len(t, main.Ports, 4)
		assert.Equal(t, int32(devicesv1.DefaultInternalLifecyclePort), main.Ports[0].ContainerPort)
		assert.Equal(t, int32(deviceobj.DefaultHardwarePort), main.Ports[1].ContainerPort)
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
		plan, err := deviceobj.PlanRuntime(store.Current(), managerconfig.DeviceInput{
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

		pod, err := deviceobj.BuildPod(
			testNamespace,
			"rc-device-ios-dev",
			"rc-device-ios-dev-state",
			"rc-device-ios-dev-internal-token",
			"rc-device-ios-dev-token",
			plan,
			map[string]string{
				deviceobj.LabelDeviceName: deviceOwnerName,
			},
			nil,
			false,
		)
		require.NoError(t, err)

		require.Len(t, pod.Spec.ResourceClaims, 1)
		assert.Equal(t, deviceobj.DeviceGPUClaimName, pod.Spec.ResourceClaims[0].Name)
		require.NotNil(t, pod.Spec.ResourceClaims[0].ResourceClaimTemplateName)
		assert.Equal(t, plan.DesiredGPUTemplate.Name, *pod.Spec.ResourceClaims[0].ResourceClaimTemplateName)

		main := pod.Spec.Containers[0]
		assert.Contains(t, main.Command, deviceobj.RcKubeMountPath+"/rc-kube")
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

		overridePod, overrideErr := deviceobj.BuildPod(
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
			if vol.Name == deviceobj.RcKubeVolumeName && vol.Image != nil && vol.Image.Reference == "registry.example.com/rc/rc-kube:latest" {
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
	plan, err := deviceobj.PlanRuntime(nil, in)
	require.NoError(t, err)
	assert.Equal(t, "10Gi", plan.StorageSize.ToPtr().String())
	assert.Equal(t, "example/static", plan.RCKubeImage)
	assert.Equal(t, def.Spec.Image, plan.Image)
	assert.Nil(t, plan.VolumeMode.ToPtr())

	snapshot := new(managerconfig.Snapshot)
	snapshot.Config.Runtime.RCKubeImage = "example/manager"

	def.Spec.Defaults.StorageSize = new(resource.MustParse("12Gi"))
	def.Spec.Defaults.RuntimeClassName = new("sysbox-runc")
	plan, err = deviceobj.PlanRuntime(snapshot, in)
	require.NoError(t, err)
	assert.Equal(t, "12Gi", plan.StorageSize.ToPtr().String())
	assert.Equal(t, "example/manager", plan.RCKubeImage)
	assert.Equal(t, "sysbox-runc", plan.RuntimeClassName.ToValue())
	assert.False(t, plan.RuntimeDef.SupportsVolumeMode(corev1.PersistentVolumeBlock))

	in.Device.Spec.Storage = &devicesv1alpha1.DeviceStorageSpec{Size: new(resource.MustParse("15Gi"))}
	in.Device.Spec.RuntimeClassName = new("")
	in.Device.Spec.Image = "example/custom"
	plan, err = deviceobj.PlanRuntime(snapshot, in)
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
// Pin the digest produced by the planner (including OSBuild so changing
// DeviceDefinition.spec.os.build invalidates incompatible warm replicas).
func TestDevicePoolKey(t *testing.T) {
	t.Parallel()

	def := sampleDeviceDefinition()
	plan, err := deviceobj.PlanRuntime(nil, managerconfig.DeviceInput{
		Definition: def,
		WarmPool:   new(devicesv1alpha1.DeviceWarmPool),
	})
	require.NoError(t, err)
	assert.Equal(t, "32da1a4df7dcdc6d4372aedc915c2efa1fbff495d4f72539ee01c4f6759d9b87", plan.PoolKeyDigest)

	defNextBuild := sampleDeviceDefinition()
	defNextBuild.Spec.OS.Build = "24C9999"
	nextPlan, err := deviceobj.PlanRuntime(nil, managerconfig.DeviceInput{
		Definition: defNextBuild,
		WarmPool:   new(devicesv1alpha1.DeviceWarmPool),
	})
	require.NoError(t, err)
	assert.NotEqual(t, plan.PoolKeyDigest, nextPlan.PoolKeyDigest)
}
