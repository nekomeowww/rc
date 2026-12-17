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

package managerconfig

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/util/validation/field"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

const (
	testSysboxRC = "sysbox-runc"
	testPoolKey  = "pool"
	testGPUPool  = "gpu-pool"
)

func TestResolveRuntimeDefinition(t *testing.T) {
	t.Parallel()

	t.Run("applies matching definitions in priority then metadata.name order", func(t *testing.T) {
		t.Parallel()

		defs := []configsv1alpha1.RuntimeDefinition{
			{
				Name: "b-high",
				Spec: configsv1alpha1.RuntimeDefinitionSpec{
					Priority: 20,
					Match: configsv1alpha1.RuntimeDefinitionMatch{
						RuntimeClasses: []string{"sysbox-*"},
						When:           "hasGPU || hasResourceClaims",
					},
					Pod: &runtimedef.PodRequirements{
						NodeSelector: map[string]string{testPoolKey: testGPUPool},
					},
					Capabilities: &runtimedef.Capabilities{
						Resources: &runtimedef.ResourcesCapability{
							GPU: runtimedef.NewGPUCapabilityHostDevice(),
						},
					},
				},
			},
			{
				Name: "a-low",
				Spec: configsv1alpha1.RuntimeDefinitionSpec{
					Priority: 10,
					Match: configsv1alpha1.RuntimeDefinitionMatch{
						RuntimeClasses: []string{"sysbox-*"},
					},
					Pod: &runtimedef.PodRequirements{
						NodeSelector: map[string]string{testPoolKey: "cpu"},
					},
					Capabilities: &runtimedef.Capabilities{
						Resources: &runtimedef.ResourcesCapability{
							GPU: runtimedef.NewGPUCapabilityDisabled(),
						},
					},
				},
			},
		}

		gpuCtx := EvalContext{
			Namespace:    "default",
			Name:         "ws-gpu",
			RuntimeClass: testSysboxRC,
			HasGPU:       true,
		}
		got := ResolveRuntimeDefinition(gpuCtx, defs)
		require.NotNil(t, got.Pod)
		assert.Equal(t, map[string]string{testPoolKey: testGPUPool}, got.Pod.NodeSelector)
		assert.Equal(t, runtimedef.GPUModeHostDevice, got.GPUMode())

		cpuCtx := EvalContext{
			Namespace:    "default",
			Name:         "ws-cpu",
			RuntimeClass: testSysboxRC,
		}
		gotCPU := ResolveRuntimeDefinition(cpuCtx, defs)
		require.NotNil(t, gotCPU.Pod)
		assert.Equal(t, map[string]string{testPoolKey: "cpu"}, gotCPU.Pod.NodeSelector)
		assert.Equal(t, runtimedef.GPUModeDisabled, gotCPU.GPUMode())
	})

	t.Run("breaks priority ties lexicographically by name and ignores invalid CEL", func(t *testing.T) {
		t.Parallel()

		defs := []configsv1alpha1.RuntimeDefinition{
			{
				Name: "z-second",
				Spec: configsv1alpha1.RuntimeDefinitionSpec{
					Priority: 10,
					Capabilities: &runtimedef.Capabilities{
						Storage: &runtimedef.StorageCapability{
							LXCFS: runtimedef.NewToggleCapability(true),
						},
					},
				},
			},
			{
				Name: "a-first",
				Spec: configsv1alpha1.RuntimeDefinitionSpec{
					Priority: 10,
					Capabilities: &runtimedef.Capabilities{
						Storage: &runtimedef.StorageCapability{
							LXCFS: runtimedef.NewToggleCapability(false),
						},
					},
				},
			},
			{
				Name: "bad-cel",
				Spec: configsv1alpha1.RuntimeDefinitionSpec{
					Priority: 99,
					Match: configsv1alpha1.RuntimeDefinitionMatch{
						When: "this is not valid CEL !!!",
					},
					Capabilities: &runtimedef.Capabilities{
						Docker: runtimedef.NewDockerCapabilityDisabled(),
					},
				},
			},
		}

		got := ResolveRuntimeDefinition(EvalContext{RuntimeClass: testSysboxRC}, defs)
		assert.True(t, got.LXCFSSupported())
		assert.Equal(t, runtimedef.DockerModeUnprivileged, got.DockerMode())
	})
}

func TestGPUDRAConfigValidateAndClone(t *testing.T) {
	t.Parallel()

	t.Run("validates DRA mode requirements", func(t *testing.T) {
		t.Parallel()

		cfg := &GPUConfig{
			Mode: GPUModeDRA,
			DRA: &GPUDRAConfig{
				DriverType:      DRADriverTypeHostDevice,
				DeviceClassName: "gpu.nvidia.com",
			},
		}
		gpuPath := field.NewPath("gpu")
		assert.Empty(t, cfg.validate(gpuPath))

		cloned := cfg.clone()
		require.NotNil(t, cloned.DRA)
		assert.NotSame(t, cfg.DRA, cloned.DRA)
		assert.Equal(t, cfg.DRA.DeviceClassName, cloned.DRA.DeviceClassName)

		badMode := &GPUConfig{Mode: GPUMode("invalid")}
		assert.NotEmpty(t, badMode.validate(gpuPath))

		missingClass := &GPUConfig{Mode: GPUModeDRA, DRA: new(GPUDRAConfig)}
		assert.NotEmpty(t, missingClass.validate(gpuPath))

		badDriver := &GPUConfig{
			Mode: GPUModeDRA,
			DRA: &GPUDRAConfig{
				DriverType:      DRADriverType("bogus"),
				DeviceClassName: "gpu.nvidia.com",
			},
		}
		assert.NotEmpty(t, badDriver.validate(gpuPath))
	})

	t.Run("caches compiled CEL expressions across repeated evaluations", func(t *testing.T) {
		t.Parallel()

		prog1, err := compileWhenExpression("hasGPU && runtimeClass == 'sysbox-runc'")
		require.NoError(t, err)
		require.NotNil(t, prog1)

		prog2, err := compileWhenExpression("  hasGPU && runtimeClass == 'sysbox-runc'  ")
		require.NoError(t, err)
		assert.Equal(t, prog1, prog2)

		_, err = compileWhenExpression("1 + 2")
		require.Error(t, err)
	})
}
