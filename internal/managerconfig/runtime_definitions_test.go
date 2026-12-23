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
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/util/validation/field"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

const (
	testTeamGlob       = "team-*"
	testSysboxGlob     = "sysbox-*"
	testInvalidCEL     = "this is not valid CEL !!!"
	testOtherNamespace = "default"
	testSysboxRC       = "sysbox-runc"
	testPoolKey        = "pool"
	testGPUPool        = "gpu-pool"
	testDeviceClass    = "gpu.nvidia.com"
)

func TestResolveRuntimeDefinition(t *testing.T) {
	t.Parallel()

	t.Run("returns default definition when defs is empty", func(t *testing.T) {
		t.Parallel()

		got := ResolveRuntimeDefinition(EvalContext{RuntimeClass: testSysboxRC}, nil)
		assert.Equal(t, runtimedef.ResolveDefault(testSysboxRC), got)
	})

	t.Run("applies matching definitions in priority then metadata.name order without mutating input", func(t *testing.T) {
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

		got.Pod.NodeSelector[testPoolKey] = "modified"
		got.Capabilities.Resources.GPU.HostDevice = nil

		assert.Equal(t, testGPUPool, defs[0].Spec.Pod.NodeSelector[testPoolKey])
		assert.NotNil(t, defs[0].Spec.Capabilities.Resources.GPU.HostDevice)

		// Caller slice order must remain untouched.
		assert.Equal(t, "b-high", defs[0].Name)
		assert.Equal(t, "a-low", defs[1].Name)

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

	t.Run("matches hasResourceClaims-only CEL expression", func(t *testing.T) {
		t.Parallel()

		defs := []configsv1alpha1.RuntimeDefinition{
			{
				Name: "dra-only",
				Spec: configsv1alpha1.RuntimeDefinitionSpec{
					Priority: 10,
					Match: configsv1alpha1.RuntimeDefinitionMatch{
						When: "hasResourceClaims && !hasGPU",
					},
					Pod: &runtimedef.PodRequirements{
						NodeSelector: map[string]string{testPoolKey: "dra-pool"},
					},
				},
			},
		}

		matched := ResolveRuntimeDefinition(EvalContext{
			RuntimeClass:      testSysboxRC,
			HasResourceClaims: true,
		}, defs)
		require.NotNil(t, matched.Pod)
		assert.Equal(t, map[string]string{testPoolKey: "dra-pool"}, matched.Pod.NodeSelector)

		unmatched := ResolveRuntimeDefinition(EvalContext{
			RuntimeClass:      testSysboxRC,
			HasGPU:            true,
			HasResourceClaims: true,
		}, defs)
		assert.Equal(t, runtimedef.ResolveDefault(testSysboxRC), unmatched)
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

func TestCompileRuntimeMatch(t *testing.T) {
	t.Parallel()

	gpuMatch := &configsv1alpha1.RuntimeDefinitionMatch{
		RuntimeClasses: []string{testSysboxGlob},
		Namespaces:     []string{testTeamGlob},
		Labels:         map[string]string{testPoolKey: testGPUPool},
		When:           "hasGPU || hasResourceClaims",
	}
	selected := EvalContext{
		Namespace:    "team-a",
		RuntimeClass: testSysboxRC,
		Labels:       map[string]string{testPoolKey: testGPUPool},
		HasGPU:       true,
	}

	t.Run("selects a workload that every selector and the when expression match", func(t *testing.T) {
		t.Parallel()

		matcher, err := CompileRuntimeMatch(gpuMatch)
		require.NoError(t, err)
		assert.True(t, matcher.Matches(selected))
	})

	t.Run("rejects a workload that the when expression does not match", func(t *testing.T) {
		t.Parallel()

		matcher, err := CompileRuntimeMatch(gpuMatch)
		require.NoError(t, err)

		cpuOnly := selected
		cpuOnly.HasGPU = false
		assert.False(t, matcher.Matches(cpuOnly))
	})

	t.Run("rejects a workload in another namespace", func(t *testing.T) {
		t.Parallel()

		matcher, err := CompileRuntimeMatch(gpuMatch)
		require.NoError(t, err)

		other := selected
		other.Namespace = testOtherNamespace
		assert.False(t, matcher.Matches(other))
	})

	t.Run("returns the compile error of an invalid when expression", func(t *testing.T) {
		t.Parallel()

		_, err := CompileRuntimeMatch(&configsv1alpha1.RuntimeDefinitionMatch{When: testInvalidCEL})
		require.Error(t, err)
	})

	t.Run("static match ignores the when expression", func(t *testing.T) {
		t.Parallel()

		matcher := CompileStaticRuntimeMatch(&configsv1alpha1.RuntimeDefinitionMatch{
			RuntimeClasses: []string{testSysboxGlob},
			When:           testInvalidCEL,
		})
		assert.True(t, matcher.Matches(EvalContext{RuntimeClass: testSysboxRC}))
		assert.False(t, matcher.Matches(EvalContext{RuntimeClass: "runc"}))
	})
}

func TestGPUDRAConfigValidateAndClone(t *testing.T) {
	t.Parallel()

	gpuPath := field.NewPath("gpu")

	t.Run("validates DRA mode requirements", func(t *testing.T) {
		t.Parallel()

		cfg := &GPUConfig{
			Mode: GPUModeDRA,
			DRA: &GPUDRAConfig{
				DriverType:      DRADriverTypeHostDevice,
				DeviceClassName: testDeviceClass,
			},
		}
		assert.Empty(t, cfg.validate(gpuPath))

		cloned := Merge(ManagerConfig{GPU: *cfg}, ManagerConfig{}).GPU
		require.NotNil(t, cloned.DRA)
		assert.NotSame(t, cfg.DRA, cloned.DRA)
		assert.Equal(t, cfg.DRA.DeviceClassName, cloned.DRA.DeviceClassName)

		badMode := &GPUConfig{Mode: GPUMode("invalid")}
		assert.NotEmpty(t, badMode.validate(gpuPath))

		nilDRA := &GPUConfig{Mode: GPUModeDRA}
		errs := nilDRA.validate(gpuPath)
		require.Len(t, errs, 1)
		assert.Equal(t, "gpu.dra.deviceClassName", errs[0].Field)

		missingClass := &GPUConfig{Mode: GPUModeDRA, DRA: new(GPUDRAConfig)}
		errs = missingClass.validate(gpuPath)
		require.Len(t, errs, 1)
		assert.Equal(t, "gpu.dra.deviceClassName", errs[0].Field)

		badDriver := &GPUConfig{
			Mode: GPUModeDRA,
			DRA: &GPUDRAConfig{
				DriverType:      DRADriverType("bogus"),
				DeviceClassName: testDeviceClass,
			},
		}
		errs = badDriver.validate(gpuPath)
		require.Len(t, errs, 1)
		assert.Equal(t, "gpu.dra.driverType", errs[0].Field)
	})

	t.Run("validates DRA driverType even in Extended mode without requiring deviceClassName", func(t *testing.T) {
		t.Parallel()

		badDriver := &GPUConfig{
			Mode: GPUModeExtended,
			DRA: &GPUDRAConfig{
				DriverType: DRADriverType("bogus"),
			},
		}
		errs := badDriver.validate(gpuPath)
		require.Len(t, errs, 1)
		assert.Equal(t, "gpu.dra.driverType", errs[0].Field)

		validExtended := &GPUConfig{
			Mode: GPUModeExtended,
			DRA: &GPUDRAConfig{
				DriverType: DRADriverTypeVFIO,
			},
		}
		assert.Empty(t, validExtended.validate(gpuPath))
	})

	t.Run("clones and merges GPUConfig with nil DRA", func(t *testing.T) {
		t.Parallel()

		base := ManagerConfig{
			GPU: GPUConfig{
				Mode:     GPUModeExtended,
				Resource: DefaultGPUResource,
			},
		}
		clonedGPU := Merge(base, ManagerConfig{}).GPU
		assert.Nil(t, clonedGPU.DRA)
		assert.Equal(t, base.GPU, clonedGPU)

		mergedNil := Merge(base, ManagerConfig{
			GPU: GPUConfig{
				MemoryResource: DefaultGPUMemoryResource,
			},
		})
		assert.Nil(t, mergedNil.GPU.DRA)
		assert.Equal(t, DefaultGPUResource, mergedNil.GPU.Resource)
		assert.Equal(t, DefaultGPUMemoryResource, mergedNil.GPU.MemoryResource)

		overlay := ManagerConfig{
			GPU: GPUConfig{
				Mode: GPUModeDRA,
				DRA: &GPUDRAConfig{
					DeviceClassName: testDeviceClass,
					DriverType:      DRADriverTypeHostDevice,
				},
			},
		}
		mergedDRA := Merge(base, overlay)
		require.NotNil(t, mergedDRA.GPU.DRA)
		assert.NotSame(t, overlay.GPU.DRA, mergedDRA.GPU.DRA)
		assert.Equal(t, testDeviceClass, mergedDRA.GPU.DRA.DeviceClassName)
		assert.Nil(t, base.GPU.DRA)
	})
}

func TestCompileWhenExpression(t *testing.T) {
	t.Parallel()

	t.Run("caches compiled CEL expressions across repeated evaluations", func(t *testing.T) {
		t.Parallel()

		prog1, err := compileWhenExpression("hasGPU && runtimeClass == 'sysbox-runc'")
		require.NoError(t, err)
		require.NotNil(t, prog1)

		prog2, err := compileWhenExpression("  hasGPU && runtimeClass == 'sysbox-runc'  ")
		require.NoError(t, err)
		assert.Equal(t, prog1, prog2)
	})

	t.Run("does not cache invalid syntax or non-bool expressions", func(t *testing.T) {
		t.Parallel()

		nonBoolExpr := "1 + 2"
		_, err := compileWhenExpression(nonBoolExpr)
		require.Error(t, err)

		_, cached := compiledWhenCache.get(nonBoolExpr)
		assert.False(t, cached)

		badSyntaxExpr := "hasGPU &&&"
		_, err = compileWhenExpression(badSyntaxExpr)
		require.Error(t, err)

		_, cached = compiledWhenCache.get(badSyntaxExpr)
		assert.False(t, cached)
	})

	t.Run("enforces bounded cache capacity", func(t *testing.T) {
		t.Parallel()

		prog, err := compileWhenExpression("hasGPU")
		require.NoError(t, err)

		cache := newCELProgramCache(2)
		cache.put("a", prog)
		cache.put("b", prog)
		assert.Equal(t, 2, cache.len())

		// Updating an existing key does not trigger eviction.
		cache.put("a", prog)
		assert.Equal(t, 2, cache.len())

		// Inserting a new key past capacity resets the cache before storing.
		cache.put("c", prog)
		assert.Equal(t, 1, cache.len())

		_, ok := cache.get("c")
		assert.True(t, ok)

		_, ok = cache.get("a")
		assert.False(t, ok)

		// Compiling more unique expressions than compiledWhenCacheMax keeps the
		// package cache strictly within its bound.
		for i := range compiledWhenCacheMax + 10 {
			expr := fmt.Sprintf("name == 'ws-%d'", i)
			_, compileErr := compileWhenExpression(expr)
			require.NoError(t, compileErr)
		}

		assert.LessOrEqual(t, compiledWhenCache.len(), compiledWhenCacheMax)
	})
}
