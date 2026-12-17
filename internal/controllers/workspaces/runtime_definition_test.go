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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/utils/ptr"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

const (
	testKataRuntimeClass   = "kata-clh-runtime-rs"
	testSysboxRuntimeClass = "sysbox-runc"
	testSysboxGlob         = "sysbox-*"
)

func TestPlanRuntimeDefinition(t *testing.T) {
	t.Parallel()

	t.Run("plans sysbox unprivileged DinD with hostUsers=false and Filesystem Docker fallback", func(t *testing.T) {
		t.Parallel()

		cfg := reconciledManagerConfig{
			docker: DockerConfig{
				RuntimeClass:      testKataRuntimeClass,
				StorageVolumeMode: DockerStorageVolumeModeBlock,
			},
		}

		plan, rej := planRuntimeDefinition(runtimeDefinitionInput{
			OS:               corev1.Linux,
			RuntimeClassName: ptr.To("sysbox-runc"),
			DockerEnabled:    true,
			HomeBlockVolume:  false,
		}, cfg)
		require.Nil(t, rej)
		assert.Equal(t, "sysbox-runc", plan.RuntimeClassName)
		require.NotNil(t, plan.HostUsers)
		assert.False(t, *plan.HostUsers)
		assert.True(t, plan.DockerUnprivileged)
		assert.False(t, plan.UseBlockDocker, "sysbox must fall back to Filesystem Docker volume even when global mode is block")
		assert.False(t, plan.UseLXCFS)
	})

	t.Run("rejects sysbox when actual home PVC is Block", func(t *testing.T) {
		t.Parallel()

		_, rej := planRuntimeDefinition(runtimeDefinitionInput{
			OS:               corev1.Linux,
			RuntimeClassName: ptr.To("sysbox-runc"),
			HomeBlockVolume:  true,
		}, reconciledManagerConfig{})
		require.NotNil(t, rej)
		assert.Equal(t, reasonIncompatibleRuntimeCapabilities, rej.Reason)
		assert.Contains(t, rej.Message, "volumeMode=Block")
	})

	t.Run("rejects gvisor with DinD and accepts gvisor nvproxy with host-device DRA GPU", func(t *testing.T) {
		t.Parallel()

		cfg := reconciledManagerConfig{
			gpuMode: managerconfig.GPUModeDRA,
			gpuDRA: &managerconfig.GPUDRAConfig{
				DeviceClassName: "gpu.example.com",
				DriverType:      managerconfig.DRADriverTypeHostDevice,
			},
		}

		_, rej := planRuntimeDefinition(runtimeDefinitionInput{
			OS:               corev1.Linux,
			RuntimeClassName: ptr.To("gvisor"),
			DockerEnabled:    true,
		}, cfg)
		require.NotNil(t, rej)
		assert.Equal(t, reasonIncompatibleRuntimeCapabilities, rej.Reason)

		plan, rej := planRuntimeDefinition(runtimeDefinitionInput{
			OS:               corev1.Linux,
			RuntimeClassName: ptr.To("gvisor"),
			HasGPU:           true,
		}, cfg)
		require.Nil(t, rej)
		assert.NotNil(t, plan.Definition.Capabilities.Resources.GPU.NVProxy)
	})

	t.Run("rejects kata with host-device DRA GPU", func(t *testing.T) {
		t.Parallel()

		cfg := reconciledManagerConfig{
			gpuMode: managerconfig.GPUModeDRA,
			gpuDRA: &managerconfig.GPUDRAConfig{
				DeviceClassName: "gpu.example.com",
				DriverType:      managerconfig.DRADriverTypeHostDevice,
			},
		}

		_, rej := planRuntimeDefinition(runtimeDefinitionInput{
			OS:               corev1.Linux,
			RuntimeClassName: ptr.To(testKataRuntimeClass),
			HasGPU:           true,
		}, cfg)
		require.NotNil(t, rej)
		assert.Equal(t, reasonIncompatibleRuntimeCapabilities, rej.Reason)
		assert.Contains(t, rej.Message, "VFIO")
	})

	t.Run("rejects unsafe default runtime DinD unless explicitly allowed", func(t *testing.T) {
		t.Parallel()

		_, rej := planRuntimeDefinition(runtimeDefinitionInput{
			OS:            corev1.Linux,
			DockerEnabled: true,
		}, reconciledManagerConfig{})
		require.NotNil(t, rej)
		assert.Equal(t, reasonIncompatibleRuntimeCapabilities, rej.Reason)

		_, rej = planRuntimeDefinition(runtimeDefinitionInput{
			OS:            corev1.Linux,
			DockerEnabled: true,
		}, reconciledManagerConfig{
			docker: DockerConfig{
				AllowUnsafeDefaultRuntime: true,
			},
		})
		require.Nil(t, rej)
	})

	t.Run("applies CEL when rule and Pod affinity overlay on matching GPU workspace", func(t *testing.T) {
		t.Parallel()

		affinity := &corev1.Affinity{
			NodeAffinity: &corev1.NodeAffinity{
				RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
					NodeSelectorTerms: []corev1.NodeSelectorTerm{
						{
							MatchExpressions: []corev1.NodeSelectorRequirement{
								{
									Key:      "gpu.example.com/pool",
									Operator: corev1.NodeSelectorOpIn,
									Values:   []string{"sysbox"},
								},
							},
						},
					},
				},
			},
		}

		runtimeDefs := []configsv1alpha1.RuntimeDefinition{
			{
				Name: "sysbox-gpu-affinity",
				Spec: configsv1alpha1.RuntimeDefinitionSpec{
					Priority: 10,
					Match: configsv1alpha1.RuntimeDefinitionMatch{
						RuntimeClasses: []string{testSysboxGlob},
						When:           "hasGPU",
					},
					Pod: &runtimedef.PodRequirements{
						Affinity: affinity,
					},
					Capabilities: &runtimedef.Capabilities{
						Resources: &runtimedef.ResourcesCapability{
							CPU: &runtimedef.ResourceResizeCapability{
								ResizeBehavior: &runtimedef.ResourceResizeBehavior{InPlace: &runtimedef.ResourceResizeBehaviorInPlace{}},
							},
							Memory: &runtimedef.ResourceResizeCapability{
								ResizeBehavior: &runtimedef.ResourceResizeBehavior{InPlace: &runtimedef.ResourceResizeBehaviorInPlace{}},
							},
						},
					},
				},
			},
		}

		withGPU, rej := planRuntimeDefinition(runtimeDefinitionInput{
			OS:                 corev1.Linux,
			RuntimeClassName:   ptr.To(testSysboxRuntimeClass),
			HasGPU:             true,
			RuntimeDefinitions: runtimeDefs,
		}, reconciledManagerConfig{})
		require.Nil(t, rej)
		assert.Equal(t, affinity, withGPU.Placement.Affinity)
		assert.True(t, withGPU.Definition.SupportsInPlaceResize())

		withoutGPU, rej := planRuntimeDefinition(runtimeDefinitionInput{
			OS:                 corev1.Linux,
			RuntimeClassName:   ptr.To(testSysboxRuntimeClass),
			HasGPU:             false,
			RuntimeDefinitions: runtimeDefs,
		}, reconciledManagerConfig{})
		require.Nil(t, rej)
		assert.Nil(t, withoutGPU.Placement.Affinity)
		assert.False(t, withoutGPU.Definition.SupportsInPlaceResize())
	})
	t.Run("preserves docker tolerations when RuntimeDefinition only sets nodeSelector", func(t *testing.T) {
		t.Parallel()

		defs := []configsv1alpha1.RuntimeDefinition{
			{
				Name: "sysbox-node-only",
				Spec: configsv1alpha1.RuntimeDefinitionSpec{
					Match: configsv1alpha1.RuntimeDefinitionMatch{
						RuntimeClasses: []string{testSysboxGlob},
					},
					Pod: &runtimedef.PodRequirements{
						NodeSelector: map[string]string{"sysbox-runtime": "running"},
					},
				},
			},
		}

		plan, rej := planRuntimeDefinition(runtimeDefinitionInput{
			OS:                 corev1.Linux,
			RuntimeClassName:   new(testSysboxRuntimeClass),
			DockerEnabled:      true,
			RuntimeDefinitions: defs,
		}, reconciledManagerConfig{
			docker: DockerConfig{
				RuntimeClass: testSysboxRuntimeClass,
				Tolerations:  []corev1.Toleration{{Key: "dind", Operator: corev1.TolerationOpExists}},
			},
		})
		require.Nil(t, rej)
		assert.Equal(t, map[string]string{"sysbox-runtime": "running"}, plan.Placement.NodeSelector)
		require.Len(t, plan.Placement.Tolerations, 1)
		assert.Equal(t, "dind", plan.Placement.Tolerations[0].Key)
	})

	t.Run("rejects DataPlane on Kata without podCertificateSigner", func(t *testing.T) {
		t.Parallel()

		_, rej := planRuntimeDefinition(runtimeDefinitionInput{
			OS:               corev1.Linux,
			RuntimeClassName: new(testKataRuntimeClass),
			DataPlaneEnabled: true,
		}, reconciledManagerConfig{})
		require.NotNil(t, rej)
		assert.Equal(t, reasonIncompatibleRuntimeCapabilities, rej.Reason)
		assert.Contains(t, rej.Message, "podCertificateSigner")
	})

	t.Run("filters RuntimeDefinition watch namespaces via glob patterns", func(t *testing.T) {
		t.Parallel()

		def := &configsv1alpha1.RuntimeDefinition{
			Spec: configsv1alpha1.RuntimeDefinitionSpec{
				Match: configsv1alpha1.RuntimeDefinitionMatch{
					Namespaces: []string{"team-*"},
				},
			},
		}
		assert.True(t, runtimeDefinitionMatchesNamespace(def, "team-ai"))
		assert.False(t, runtimeDefinitionMatchesNamespace(def, "default"))
		assert.True(t, runtimeDefinitionMatchesNamespace(nil, "default"))
	})
}

func TestWarmPoolTemplateHashIncludesRuntimeDefaults(t *testing.T) {
	t.Parallel()

	pool := &workspacesv1alpha1.WorkspaceWarmPool{
		Spec: workspacesv1alpha1.WorkspaceWarmPoolSpec{
			Image: "registry.example.com/runner:v1",
			Storage: workspacesv1alpha1.PersistentStorageSpec{
				Size: resource.MustParse("10Gi"),
			},
		},
	}

	h1, err := warmPoolTemplateHash(pool, reconciledManagerConfig{
		defaultRuntimeClassName: testKataRuntimeClass,
	}, nil)
	require.NoError(t, err)

	h2, err := warmPoolTemplateHash(pool, reconciledManagerConfig{
		defaultRuntimeClassName: testSysboxRuntimeClass,
	}, nil)
	require.NoError(t, err)

	assert.NotEqual(t, h1, h2, "changing defaultRuntimeClassName must invalidate warm pool template hash")

	h3, err := warmPoolTemplateHash(pool, reconciledManagerConfig{
		defaultRuntimeClassName: testSysboxRuntimeClass,
	}, []configsv1alpha1.RuntimeDefinition{
		{
			Name: "sysbox-lxcfs",
			Spec: configsv1alpha1.RuntimeDefinitionSpec{
				Match: configsv1alpha1.RuntimeDefinitionMatch{
					RuntimeClasses: []string{testSysboxGlob},
				},
				Capabilities: &runtimedef.Capabilities{
					Storage: &runtimedef.StorageCapability{
						LXCFS: &runtimedef.ToggleCapability{Supported: ptr.To(true)},
					},
				},
			},
		},
	})
	require.NoError(t, err)

	assert.NotEqual(t, h2, h3, "changing effective RuntimeDefinition must invalidate warm pool template hash")
}
