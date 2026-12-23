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
	stderrors "errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/pkg/cfval"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

func requireConditionError(t *testing.T, err error) *reconcilex.ConditionError {
	t.Helper()

	condErr, ok := stderrors.AsType[*reconcilex.ConditionError](err)
	require.True(t, ok, "expected *reconcilex.ConditionError, got %T (%v)", err, err)

	return condErr
}

const (
	blockOnlyClass         = "custom-block-only"
	sandboxClass           = "gvisor"
	testKataRuntimeClass   = "kata-clh-runtime-rs"
	testSysboxRuntimeClass = "sysbox-runc"
	testSysboxGlob         = "sysbox-*"
)

func TestPlanRuntimeDefinition(t *testing.T) {
	t.Parallel()

	t.Run("plans sysbox unprivileged DinD with hostUsers=false and Filesystem Docker fallback", func(t *testing.T) {
		t.Parallel()

		plan, err := PlanRuntimeDefinition(runtimeDefinitionInput{
			OS:          corev1.Linux,
			EvalContext: managerconfig.EvalContext{RuntimeClass: "sysbox-runc"},
			Docker: &DockerConfig{
				RuntimeClass:      testKataRuntimeClass,
				StorageVolumeMode: DockerStorageVolumeModeBlock,
			},
		})
		require.NoError(t, err)
		assert.Equal(t, "sysbox-runc", plan.RuntimeClassName)
		require.NotNil(t, plan.HostUsers)
		assert.False(t, *plan.HostUsers)
		assert.True(t, plan.DockerUnprivileged)
		assert.False(t, plan.UseBlockDocker, "sysbox must fall back to Filesystem Docker volume even when global mode is block")
		assert.False(t, plan.UseLXCFS)
	})

	t.Run("rejects sysbox when actual home PVC is Block", func(t *testing.T) {
		t.Parallel()

		plan, err := PlanRuntimeDefinition(runtimeDefinitionInput{
			OS:          corev1.Linux,
			EvalContext: managerconfig.EvalContext{RuntimeClass: "sysbox-runc"},
			HomeVolume:  homeVolumeInput{Existing: cfval.Of(corev1.PersistentVolumeBlock, cfval.SourceObserved)},
		})
		assert.Nil(t, plan)
		rej := requireConditionError(t, err)
		assert.Equal(t, ReasonIncompatibleRuntimeCapabilities, rej.Reason)
		assert.Contains(t, rej.Message, "volumeMode=Block")
	})

	t.Run("falls back to first supported mode when RuntimeDefinition only supports Block", func(t *testing.T) {
		t.Parallel()

		blockOnlyDef := configsv1alpha1.RuntimeDefinition{
			Name: blockOnlyClass,
			Spec: configsv1alpha1.RuntimeDefinitionSpec{
				Match: configsv1alpha1.RuntimeDefinitionMatch{
					RuntimeClasses: []string{blockOnlyClass},
				},
				Capabilities: &runtimedef.Capabilities{
					Storage: &runtimedef.StorageCapability{
						Volume: runtimedef.NewStorageVolumeCapability(corev1.PersistentVolumeBlock),
					},
				},
			},
		}

		plan, err := PlanRuntimeDefinition(runtimeDefinitionInput{
			OS:                 corev1.Linux,
			EvalContext:        managerconfig.EvalContext{RuntimeClass: blockOnlyClass},
			RuntimeDefinitions: []configsv1alpha1.RuntimeDefinition{blockOnlyDef},
			HomeVolume:         homeVolumeInput{Requested: cfval.Of(corev1.PersistentVolumeFilesystem, cfval.SourceDefault)},
		})
		require.NoError(t, err)
		require.NotNil(t, plan)
		assert.Equal(t, corev1.PersistentVolumeBlock, plan.HomeVolume.Effective)
		assert.Equal(t, corev1.PersistentVolumeFilesystem, plan.HomeVolume.Requested.ToValue())

		_, err = PlanRuntimeDefinition(runtimeDefinitionInput{
			OS:                 corev1.Linux,
			EvalContext:        managerconfig.EvalContext{RuntimeClass: blockOnlyClass},
			HomeVolume:         homeVolumeInput{Requested: cfval.Of(corev1.PersistentVolumeFilesystem, cfval.SourceExplicit)},
			RuntimeDefinitions: []configsv1alpha1.RuntimeDefinition{blockOnlyDef},
		})
		rej := requireConditionError(t, err)
		assert.Equal(t, ReasonIncompatibleRuntimeCapabilities, rej.Reason)
		assert.Contains(t, rej.Message, "volumeMode=Filesystem")
		assert.Contains(t, rej.Message, "use Block")
	})

	t.Run("rejects gvisor with DinD and accepts gvisor nvproxy with host-device DRA GPU", func(t *testing.T) {
		t.Parallel()

		gpu := managerconfig.GPUConfig{
			Mode: managerconfig.GPUModeDRA,
			DRA: &managerconfig.GPUDRAConfig{
				DeviceClassName: "gpu.example.com",
				DriverType:      managerconfig.DRADriverTypeHostDevice,
			},
		}

		_, err := PlanRuntimeDefinition(runtimeDefinitionInput{
			OS:          corev1.Linux,
			EvalContext: managerconfig.EvalContext{RuntimeClass: sandboxClass},
			Docker:      new(DockerConfig),
			GPU:         gpu,
		})
		rej := requireConditionError(t, err)
		assert.Equal(t, ReasonIncompatibleRuntimeCapabilities, rej.Reason)

		plan, err := PlanRuntimeDefinition(runtimeDefinitionInput{
			OS:          corev1.Linux,
			EvalContext: managerconfig.EvalContext{RuntimeClass: sandboxClass, HasGPU: true},
			GPU:         gpu,
		})
		require.NoError(t, err)
		assert.NotNil(t, plan.Definition.Capabilities.Resources.GPU.NVProxy)
	})

	t.Run("rejects kata with host-device DRA GPU", func(t *testing.T) {
		t.Parallel()

		gpu := managerconfig.GPUConfig{
			Mode: managerconfig.GPUModeDRA,
			DRA: &managerconfig.GPUDRAConfig{
				DeviceClassName: "gpu.example.com",
				DriverType:      managerconfig.DRADriverTypeHostDevice,
			},
		}

		_, err := PlanRuntimeDefinition(runtimeDefinitionInput{
			OS:          corev1.Linux,
			EvalContext: managerconfig.EvalContext{RuntimeClass: testKataRuntimeClass, HasGPU: true},
			GPU:         gpu,
		})
		rej := requireConditionError(t, err)
		assert.Equal(t, ReasonIncompatibleRuntimeCapabilities, rej.Reason)
		assert.Contains(t, rej.Message, "VFIO")
	})

	t.Run("rejects unsafe default runtime DinD unless explicitly allowed", func(t *testing.T) {
		t.Parallel()

		_, err := PlanRuntimeDefinition(runtimeDefinitionInput{
			OS:     corev1.Linux,
			Docker: new(DockerConfig),
		})
		rej := requireConditionError(t, err)
		assert.Equal(t, ReasonIncompatibleRuntimeCapabilities, rej.Reason)

		_, err = PlanRuntimeDefinition(runtimeDefinitionInput{
			OS: corev1.Linux,
			Docker: &DockerConfig{
				AllowUnsafeDefaultRuntime: true,
			},
		})
		require.NoError(t, err)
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

		withGPU, err := PlanRuntimeDefinition(runtimeDefinitionInput{
			OS:                 corev1.Linux,
			EvalContext:        managerconfig.EvalContext{RuntimeClass: testSysboxRuntimeClass, HasGPU: true},
			RuntimeDefinitions: runtimeDefs,
		})
		require.NoError(t, err)
		assert.Equal(t, affinity, withGPU.Placement.Affinity)
		assert.True(t, withGPU.Definition.SupportsInPlaceResize())

		withoutGPU, err := PlanRuntimeDefinition(runtimeDefinitionInput{
			OS:                 corev1.Linux,
			EvalContext:        managerconfig.EvalContext{RuntimeClass: testSysboxRuntimeClass},
			RuntimeDefinitions: runtimeDefs,
		})
		require.NoError(t, err)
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

		plan, err := PlanRuntimeDefinition(runtimeDefinitionInput{
			OS:                 corev1.Linux,
			EvalContext:        managerconfig.EvalContext{RuntimeClass: testSysboxRuntimeClass},
			RuntimeDefinitions: defs,
			Docker: &DockerConfig{
				RuntimeClass: testSysboxRuntimeClass,
				Tolerations:  []corev1.Toleration{{Key: "dind", Operator: corev1.TolerationOpExists}},
			},
		})
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"sysbox-runtime": "running"}, plan.Placement.NodeSelector)
		require.Len(t, plan.Placement.Tolerations, 1)
		assert.Equal(t, "dind", plan.Placement.Tolerations[0].Key)
	})

	t.Run("rejects DataPlane on Kata without podCertificateSigner", func(t *testing.T) {
		t.Parallel()

		_, err := PlanRuntimeDefinition(runtimeDefinitionInput{
			OS:               corev1.Linux,
			EvalContext:      managerconfig.EvalContext{RuntimeClass: testKataRuntimeClass},
			DataPlaneEnabled: true,
		})
		rej := requireConditionError(t, err)
		assert.Equal(t, ReasonIncompatibleRuntimeCapabilities, rej.Reason)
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

	// ROOT CAUSE:
	//
	// planRuntimeDefinition previously resolved Linux RuntimeDefinitions and
	// copied def.Pod.HostUsers before checking in.OS != corev1.Linux.
	// A non-Linux Workspace (Windows or Darwin) with a Linux defaultRuntimeClassName
	// such as sysbox-runc inherited HostUsers=false onto its Pod spec.
	//
	// Returning early for non-Linux OS preserves only explicit placement fields
	// and leaves HostUsers nil.
	t.Run("non-Linux workspace does not inherit HostUsers from Linux RuntimeDefinition", func(t *testing.T) {
		t.Parallel()

		plan, err := PlanRuntimeDefinition(runtimeDefinitionInput{
			OS:           corev1.Windows,
			NodeSelector: map[string]string{"node-pool": "win"},
			Tolerations:  []corev1.Toleration{{Key: "os", Value: string(corev1.Windows), Operator: corev1.TolerationOpEqual}},
		})
		require.NoError(t, err)
		require.NotNil(t, plan)
		assert.Nil(t, plan.HostUsers)
		assert.Empty(t, plan.RuntimeClassName)
		assert.Nil(t, plan.Placement.RuntimeClassName)
		assert.Equal(t, map[string]string{"node-pool": "win"}, plan.Placement.NodeSelector)
		require.Len(t, plan.Placement.Tolerations, 1)
	})
}

func TestPlanHomeVolume(t *testing.T) {
	t.Parallel()

	volume := runtimedef.NewStorageVolumeCapability(corev1.PersistentVolumeBlock)
	def := &runtimedef.Definition{
		Capabilities: &runtimedef.Capabilities{
			Storage: &runtimedef.StorageCapability{Volume: volume},
		},
	}
	plan, err := planHomeVolume(homeVolumeInput{}, "block-only", def)
	require.NoError(t, err)
	assert.Equal(t, corev1.PersistentVolumeFilesystem, plan.Requested.ToValue())
	assert.Equal(t, corev1.PersistentVolumeBlock, plan.Effective)

	_, err = planHomeVolume(homeVolumeInput{
		RestoreFrom: cfval.Inherited(corev1.PersistentVolumeFilesystem),
	}, blockOnlyClass, def)
	assert.Equal(t, ReasonIncompatibleRuntimeCapabilities, requireConditionError(t, err).Reason)

	_, err = planHomeVolume(homeVolumeInput{
		Requested:   cfval.Explicit(corev1.PersistentVolumeFilesystem),
		RestoreFrom: cfval.Inherited(corev1.PersistentVolumeBlock),
	}, blockOnlyClass, def)
	assert.Equal(t, ReasonIncompatibleRuntimeCapabilities, requireConditionError(t, err).Reason)

	volume.Modes = nil
	_, err = planHomeVolume(homeVolumeInput{}, "no-volumes", def)
	rejection := requireConditionError(t, err)
	assert.Equal(t, ReasonIncompatibleRuntimeCapabilities, rejection.Reason)
}

func TestRuntimePlacement(t *testing.T) {
	t.Parallel()

	const poolKey = "example.com/pool"

	docker := corev1.Toleration{Key: "docker"}
	user := corev1.Toleration{Key: "user"}
	in := runtimeDefinitionInput{
		EvalContext:  managerconfig.EvalContext{RuntimeClass: "isolated"},
		NodeSelector: map[string]string{poolKey: "requested"},
		Tolerations:  []corev1.Toleration{user, docker},
		Docker: &DockerConfig{
			RuntimeClass: "isolated",
			NodeSelector: map[string]string{poolKey: "docker"},
			Tolerations:  []corev1.Toleration{docker},
		},
	}

	t.Run("uses Docker tolerations when only the selector is defined", func(t *testing.T) {
		t.Parallel()

		pod := runtimedef.PodRequirements{
			NodeSelector: map[string]string{poolKey: "runtime"},
		}
		placement := in.resolvePlacement(pod)
		assert.Equal(t, "runtime", placement.NodeSelector[poolKey])
		assert.Equal(t, []corev1.Toleration{docker, user}, placement.Tolerations)
		placement.NodeSelector[poolKey] = "changed"
		assert.Equal(t, "requested", in.NodeSelector[poolKey])
		assert.Equal(t, "runtime", pod.NodeSelector[poolKey])
	})

	t.Run("uses the Docker selector when only tolerations are defined", func(t *testing.T) {
		t.Parallel()

		pod := runtimedef.PodRequirements{
			Tolerations: []corev1.Toleration{user},
		}
		placement := in.resolvePlacement(pod)
		assert.Equal(t, "docker", placement.NodeSelector[poolKey])
		assert.Equal(t, []corev1.Toleration{user, docker}, placement.Tolerations)
	})

	t.Run("ignores Docker settings for a different runtime class", func(t *testing.T) {
		t.Parallel()

		other := in
		other.EvalContext.RuntimeClass = "unrelated-runtime"
		placement := other.resolvePlacement(runtimedef.PodRequirements{})
		assert.Equal(t, in.NodeSelector, placement.NodeSelector)
		assert.Equal(t, in.Tolerations, placement.Tolerations)
	})
}
