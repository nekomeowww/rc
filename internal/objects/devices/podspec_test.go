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
	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

// testRCKubeImage makes the Device Pods run the device Module.
const testRCKubeImage = "registry.example.com/rc/rc-kube:latest"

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
		assert.Equal(t, int32(podmanifest.DefaultInternalLifecyclePort), main.Ports[0].ContainerPort)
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
	t.Run("sets the termination grace period", func(t *testing.T) {
		t.Parallel()

		pod := buildWarmPod(t, rcKubePlan(t))

		assert.Equal(t, ptr.To(int64(podmanifest.TerminationGracePeriod.Seconds())), pod.Spec.TerminationGracePeriodSeconds)
	})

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
			Runtime: managerconfig.RuntimeConfig{RCKubeImage: testRCKubeImage},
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
		assert.Equal(t, []string{RcKubeMountPath + "/rc-kube", podmanifest.RunSubcommand}, main.Command)
		require.Len(t, main.Args, 2)
		assert.Equal(t, "--container="+podmanifest.DeviceContainerName, main.Args[0])

		manifest, err := DecodeManifest(pod)
		require.NoError(t, err)
		require.NotNil(t, manifest)
		assert.Equal(t, plan.Resolution.Plan.Fingerprint, manifest.Fingerprint)
		assert.Equal(t, &podmanifest.Device{
			InternalListen:    ":44774",
			InternalTokenFile: "/run/rc-internal/token",
			HardwareListen:    ":44775",
			HardwareTokenFile: "/run/rc-access/token",
			AutoStart:         true,
			X86Sim: &podmanifest.DeviceX86Sim{
				Model:        "iphone-duo",
				RuntimeBuild: "24B91016s",
				Fidelity:     devicedef.FidelityFast,
				DisplayPort:  7380,
				Foldable:     true,
			},
		}, manifest.Device)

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

		overrideManifest, err := DecodeManifest(overridePod)
		require.NoError(t, err)
		assert.Equal(t, "iPhone Duo", overrideManifest.Device.X86Sim.Model)
		assert.Equal(t, "24C9999", overrideManifest.Device.X86Sim.RuntimeBuild)
		assert.True(t, overrideManifest.Device.PauseWhenReady)
		assert.Empty(t, overrideManifest.Device.HardwareListen, "a Pod without an access token serves no hardware listener")
		assert.Empty(t, overrideManifest.Device.HardwareTokenFile)

		var hasRunVol bool
		for _, mount := range main.VolumeMounts {
			if mount.Name == rcKubeRunVolumeName && mount.MountPath == "/run/rc" {
				hasRunVol = true
			}
		}

		assert.True(t, hasRunVol, "expected an rc-kube-run EmptyDir at the rc-kube local socket directory")

		var hasRCKubeVol bool
		for _, vol := range pod.Spec.Volumes {
			if vol.Name == RcKubeVolumeName && vol.Image != nil && vol.Image.Reference == testRCKubeImage {
				hasRCKubeVol = true
			}
		}

		assert.True(t, hasRCKubeVol, "expected rc-kube-bin OCI ImageVolume to be attached")
	})

	// ROOT CAUSE:
	//
	// NewManifest filled only the Device entry, also when the resolved plan
	// enabled the gpu Feature. A GPU Device recorded gpu in
	// status.runtime.features, but its Pod Manifest had no gpu entry, so
	// EnabledFeatures() was empty, against the one-to-one rule of section 7
	// of the Pod Modules design.
	//
	// NewManifest now adds a gpu entry with the decided mode.
	t.Run("renders one manifest entry per enabled Feature", func(t *testing.T) {
		t.Parallel()

		def := sampleDeviceDefinition()
		def.Spec.Defaults.GPU = &devicesv1alpha1.DeviceGPU{Count: 1}

		store, err := managerconfig.NewStore(managerconfig.ManagerConfig{
			GPU: managerconfig.GPUConfig{
				Mode: managerconfig.GPUModeDRA,
				DRA: &managerconfig.GPUDRAConfig{
					DeviceClassName: "vgpu.example.com",
				},
			},
			Runtime: managerconfig.RuntimeConfig{RCKubeImage: testRCKubeImage},
		}, nil, "")
		require.NoError(t, err)

		plan, err := PlanRuntime(store.Current(), managerconfig.DeviceInput{
			Definition: def,
			Device: &devicesv1alpha1.Device{
				Namespace: testNamespace,
				Name:      testDeviceOne,
			},
		})
		require.NoError(t, err)

		features := plan.Resolution.Runtime().Features
		require.NotEmpty(t, features, "the plan enables the gpu Feature")

		manifest := NewManifest(plan, true, false)
		require.NotNil(t, manifest)
		assert.Equal(t, features, manifest.EnabledFeatures())
		require.Empty(t, manifest.Validate(nil))
	})
}

// rcKubePlan plans the sample Device with an rc-kube image, so its Pod runs
// the device Module.
func rcKubePlan(t *testing.T) *RuntimePlan {
	t.Helper()

	store, err := managerconfig.NewStore(managerconfig.ManagerConfig{
		Runtime: managerconfig.RuntimeConfig{RCKubeImage: testRCKubeImage},
	}, nil, "")
	require.NoError(t, err)

	plan, err := PlanRuntime(store.Current(), managerconfig.DeviceInput{
		Definition: sampleDeviceDefinition(),
		WarmPool:   new(devicesv1alpha1.DeviceWarmPool),
	})
	require.NoError(t, err)

	return plan
}

func buildWarmPod(t *testing.T, plan *RuntimePlan) *corev1.Pod {
	t.Helper()

	pod, err := BuildPod(
		testNamespace,
		"rc-device-warm",
		"rc-device-warm-state",
		"rc-device-warm-internal-token",
		"",
		plan,
		nil,
		map[string]string{
			AnnotationPoolKeyDigest: plan.PoolKeyDigest,
		},
		true,
	)
	require.NoError(t, err)

	return pod
}

func TestWarmPodMatchesPlan(t *testing.T) {
	t.Parallel()

	t.Run("matches a warm Pod rendered from the plan", func(t *testing.T) {
		t.Parallel()

		plan := rcKubePlan(t)
		assert.True(t, WarmPodMatchesPlan(buildWarmPod(t, plan), plan))
	})

	t.Run("rejects a warm Pod of another pool key", func(t *testing.T) {
		t.Parallel()

		plan := rcKubePlan(t)
		pod := buildWarmPod(t, plan)
		pod.Annotations[AnnotationPoolKeyDigest] = "older"

		assert.False(t, WarmPodMatchesPlan(pod, plan))
	})

	t.Run("rejects a warm Pod rendered before the device Module", func(t *testing.T) {
		t.Parallel()

		plan := rcKubePlan(t)
		pod := buildWarmPod(t, plan)
		pod.Spec.Containers[0].Command = []string{RcKubeMountPath + "/rc-kube", "serve-device", "--auto-start"}
		pod.Spec.Containers[0].Args = nil

		assert.False(t, WarmPodMatchesPlan(pod, plan))
	})

	t.Run("rejects a warm Pod whose x86sim settings differ", func(t *testing.T) {
		t.Parallel()

		plan := rcKubePlan(t)
		// RuntimePlan embeds its config by pointer, so copy it too.
		cfg := *plan.ResolvedDeviceConfig
		x86 := *cfg.Driver.X86Sim
		x86.Model = "iPhone Duo"
		cfg.Driver.X86Sim = &x86
		other := *plan
		other.ResolvedDeviceConfig = &cfg

		assert.False(t, WarmPodMatchesPlan(buildWarmPod(t, &other), plan))
	})

	// ROOT CAUSE:
	//
	// WarmPodMatchesPlan compared only the manifest fingerprint and the
	// x86sim settings. A warm Pod whose manifest served the lifecycle
	// listener on another port, read another token file, or did not
	// auto-start matched, and the Device that claimed it then failed its
	// lifecycle RPCs against the expected port.
	//
	// The matcher now compares the whole manifest, without the settings of a
	// warm Pod (hardware listener and pause-when-ready).
	t.Run("rejects a warm Pod whose lifecycle settings differ", func(t *testing.T) {
		t.Parallel()

		plan := rcKubePlan(t)

		changes := map[string]func(device *podmanifest.Device){
			"lifecycle listener": func(device *podmanifest.Device) {
				device.InternalListen = ":44000"
			},
			"lifecycle token file": func(device *podmanifest.Device) {
				device.InternalTokenFile = "/run/other/token"
			},
			"auto-start": func(device *podmanifest.Device) {
				device.AutoStart = false
				device.PauseWhenReady = false
			},
		}

		for name, change := range changes {
			pod := buildWarmPod(t, plan)
			manifest, err := DecodeManifest(pod)
			require.NoError(t, err)

			change(manifest.Device)

			encoded, err := podmanifest.Encode(manifest)
			require.NoError(t, err)

			pod.Spec.Containers[0].Args[1] = "--" + podmanifest.ManifestFlag + "=" + encoded

			assert.False(t, WarmPodMatchesPlan(pod, plan), name)
		}
	})

	t.Run("matches a warm Pod with its own hardware listener and pause-when-ready", func(t *testing.T) {
		t.Parallel()

		plan := rcKubePlan(t)
		pod, err := BuildPod(
			testNamespace,
			"rc-device-claimed",
			"rc-device-claimed-state",
			"rc-device-claimed-internal-token",
			"rc-device-claimed-token",
			plan,
			nil,
			map[string]string{
				AnnotationPoolKeyDigest: plan.PoolKeyDigest,
			},
			false,
		)
		require.NoError(t, err)

		assert.True(t, WarmPodMatchesPlan(pod, plan))
	})

	t.Run("matches a Pod without a manifest when the plan renders none", func(t *testing.T) {
		t.Parallel()

		plan, err := PlanRuntime(nil, managerconfig.DeviceInput{
			Definition: sampleDeviceDefinition(),
			WarmPool:   new(devicesv1alpha1.DeviceWarmPool),
		})
		require.NoError(t, err)

		pod := buildWarmPod(t, plan)
		assert.Empty(t, pod.Spec.Containers[0].Command, "a Pod without rc-kube runs its image entrypoint")
		assert.True(t, WarmPodMatchesPlan(pod, plan))
	})
}
