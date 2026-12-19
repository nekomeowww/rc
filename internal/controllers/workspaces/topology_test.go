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

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
)

const (
	// testLinuxTopologyHash is the topology hash of a minimal Linux runtime
	// that runs the injected rc-kube.
	testLinuxTopologyHash = "f816a5923eb4dc023db2c9887a5e065fb11cc57ecb2eb29a59a44540c5297008"
	// testImageRCKubeTopologyHash is the hash of the same runtime when it ran
	// the rc-kube of its image.
	testImageRCKubeTopologyHash = "965105d34b7fc53be3e718b27fe1284cdbc1097ae9a87b9d8edca936d5241004"
)

func TestComputeTopologyHash(t *testing.T) {
	t.Parallel()

	t.Run("ignores mutable metadata but tracks priority", func(t *testing.T) {
		t.Parallel()

		workspace := &workspacesv1alpha1.Workspace{}
		resolved := &workspaceobj.RuntimePodInputs{
			Runtime: testRCPlatform(t),
			Image:   testRunnerImage,
		}

		baseHash, err := workspaceobj.ComputeTopologyHash(workspace, resolved)
		require.NoError(t, err)
		// Adding priorityClassName kept the hash of existing Pods, so that
		// upgrade did not replace them. Injecting rc-kube changed it once.
		assert.Equal(t, testLinuxTopologyHash, baseHash)

		workspace.Spec.PodMetadata = &workspacesv1alpha1.WorkspacePodMetadata{Labels: map[string]string{testTenantLabel: testTenantA}}
		metadataHash, err := workspaceobj.ComputeTopologyHash(workspace, resolved)
		require.NoError(t, err)
		assert.Equal(t, baseHash, metadataHash, "metadata is updated in place and is not part of the topology")

		workspace.Spec.PriorityClassName = testPriorityClass
		priorityHash, err := workspaceobj.ComputeTopologyHash(workspace, resolved)
		require.NoError(t, err)
		assert.NotEqual(t, baseHash, priorityHash, "priority is immutable on a Pod and changes the topology")
	})

	t.Run("tracks resource changes that require replacement", func(t *testing.T) {
		t.Parallel()

		runtimePlatform, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Linux})
		require.NoError(t, err)

		resolved := &workspaceobj.RuntimePodInputs{
			Runtime: runtimePlatform,
			Image:   testResizeRunnerImageRef,
		}

		base := &workspacesv1alpha1.Workspace{
			Name:      testResizeWorkspaceName,
			Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				OS: corev1.Linux,
				Resources: corev1.ResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("500m"),
						corev1.ResourceMemory: resource.MustParse("512Mi"),
					},
					Limits: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("1"),
						corev1.ResourceMemory: resource.MustParse("1Gi"),
					},
				},
			},
		}

		baseHash, err := workspaceobj.ComputeTopologyHash(base, resolved)
		require.NoError(t, err)

		t.Run("keeps topology hash unchanged when cpu and memory scale within Burstable QoS", func(t *testing.T) {
			t.Parallel()

			scaled := base.DeepCopy()
			scaled.Spec.Resources.Requests[corev1.ResourceCPU] = resource.MustParse("1")
			scaled.Spec.Resources.Requests[corev1.ResourceMemory] = resource.MustParse("1Gi")
			scaled.Spec.Resources.Limits[corev1.ResourceCPU] = resource.MustParse("4")
			scaled.Spec.Resources.Limits[corev1.ResourceMemory] = resource.MustParse("8Gi")

			scaledHash, err := workspaceobj.ComputeTopologyHash(scaled, resolved)
			require.NoError(t, err)
			assert.Equal(t, baseHash, scaledHash)
		})

		t.Run("changes topology hash when QoS class changes from Burstable to Guaranteed", func(t *testing.T) {
			t.Parallel()

			guaranteed := base.DeepCopy()
			guaranteed.Spec.Resources.Requests[corev1.ResourceCPU] = resource.MustParse("2")
			guaranteed.Spec.Resources.Requests[corev1.ResourceMemory] = resource.MustParse("4Gi")
			guaranteed.Spec.Resources.Limits[corev1.ResourceCPU] = resource.MustParse("2")
			guaranteed.Spec.Resources.Limits[corev1.ResourceMemory] = resource.MustParse("4Gi")

			guaranteedHash, err := workspaceobj.ComputeTopologyHash(guaranteed, resolved)
			require.NoError(t, err)
			assert.NotEqual(t, baseHash, guaranteedHash)
		})

		t.Run("changes topology hash when resizePolicy changes", func(t *testing.T) {
			t.Parallel()

			withPolicy := base.DeepCopy()
			withPolicy.Spec.ResizePolicy = []corev1.ContainerResizePolicy{
				{
					ResourceName:  corev1.ResourceMemory,
					RestartPolicy: corev1.RestartContainer,
				},
			}

			policyHash, err := workspaceobj.ComputeTopologyHash(withPolicy, resolved)
			require.NoError(t, err)
			assert.NotEqual(t, baseHash, policyHash)
		})
	})

	t.Run("ignores GPU resource names without a GPU request", func(t *testing.T) {
		t.Parallel()

		workspace := &workspacesv1alpha1.Workspace{Spec: workspacesv1alpha1.WorkspaceSpec{Resources: corev1.ResourceRequirements{
			Limits: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2")},
		}}}
		before, err := workspaceobj.ComputeTopologyHash(workspace, &workspaceobj.RuntimePodInputs{
			RuntimePlan: workspaceobj.RuntimePlan{},
		})
		require.NoError(t, err)

		after, err := workspaceobj.ComputeTopologyHash(workspace, &workspaceobj.RuntimePodInputs{
			GPUResources: testGPUResources,
		})
		require.NoError(t, err)

		assert.Equal(t, before, after, "configuring GPU resource names does not replace Pods without spec.gpu")
	})

	t.Run("ignores hot mounts but tracks static mounts", func(t *testing.T) {
		t.Parallel()

		const (
			firstMount  = "code"
			secondMount = "second"
		)

		workspace := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Mounts: []workspacesv1alpha1.WorkspaceMount{{Name: firstMount, Path: firstMount}},
			},
		}
		resolved := &workspaceobj.RuntimePodInputs{
			Runtime: testRCPlatform(t),
			Image:   testRunnerImage,
		}
		baseHash, err := workspaceobj.ComputeTopologyHash(workspace, resolved)
		require.NoError(t, err)
		assert.NotEqual(t, "00a91221ed6ed3c1fa84ea61df8776d479c0b230f8c903495aed55a13bc0c386", baseHash, "controller upgrade changes the runtime topology")

		workspace.Spec.Mounts = append(workspace.Spec.Mounts, workspacesv1alpha1.WorkspaceMount{
			Name:        secondMount,
			Path:        secondMount,
			WorktreeRef: &workspacesv1alpha1.LocalReference{Name: secondMount},
		})
		afterMountHash, err := workspaceobj.ComputeTopologyHash(workspace, resolved)
		require.NoError(t, err)
		assert.Equal(t, baseHash, afterMountHash)

		resolved.StaticWorktreeMounts = []workspacesv1alpha1.WorkspaceMount{workspace.Spec.Mounts[1]}
		deferredHash, err := workspaceobj.ComputeTopologyHash(workspace, resolved)
		require.NoError(t, err)
		assert.NotEqual(t, baseHash, deferredHash)
	})

	t.Run("ignores lazy Docker startup", func(t *testing.T) {
		t.Parallel()

		workspace := &workspacesv1alpha1.Workspace{
			Name:      "ws-docker",
			Namespace: "tenant-a",
		}

		resolvedLazyOff := &workspaceobj.RuntimePodInputs{
			Runtime: testRCPlatform(t),
			Image:   testRunnerImage,
			Docker: &rcplatform.WorkspaceDockerPodConfig{
				Image: "docker:28-dind",
				Lazy:  false,
			},
		}

		resolvedLazyOn := &workspaceobj.RuntimePodInputs{
			Runtime: testRCPlatform(t),
			Image:   testRunnerImage,
			Docker: &rcplatform.WorkspaceDockerPodConfig{
				Image: "docker:28-dind",
				Lazy:  true,
			},
		}

		hashOff, err := workspaceobj.ComputeTopologyHash(workspace, resolvedLazyOff)
		require.NoError(t, err)

		hashOn, err := workspaceobj.ComputeTopologyHash(workspace, resolvedLazyOn)
		require.NoError(t, err)

		assert.Equal(t, hashOff, hashOn, "toggling docker.lazy must not change workspaceTopologyHash or replace running Pods")
	})

	t.Run("tracks services and their inherited environment", func(t *testing.T) {
		t.Parallel()

		platform, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Linux})
		require.NoError(t, err)

		workspace := serviceWorkspace()
		workspace.Spec.Services = nil
		plain := &workspaceobj.RuntimePodInputs{
			Runtime: platform,
			Image:   testLinuxImage,
		}
		withoutServices, err := workspaceobj.ComputeTopologyHash(workspace, plain)
		require.NoError(t, err)

		workspace.Spec.Env = append(workspace.Spec.Env, corev1.EnvVar{Name: "EXTRA", Value: "1"})
		changedEnv, err := workspaceobj.ComputeTopologyHash(workspace, plain)
		require.NoError(t, err)
		assert.Equal(t, withoutServices, changedEnv, "without services, env is read per execution and needs no new runtime")

		workspace = serviceWorkspace()
		services, environment, _, _ := workspaceobj.CompileWorkspaceServices(workspace)
		withServices := &workspaceobj.RuntimePodInputs{
			Runtime:            platform,
			Image:              testLinuxImage,
			Services:           services,
			ServiceEnvironment: environment,
		}
		first, err := workspaceobj.ComputeTopologyHash(workspace, withServices)
		require.NoError(t, err)
		assert.NotEqual(t, withoutServices, first, "adding a service takes a new runtime")

		workspace.Spec.Env = append(workspace.Spec.Env, corev1.EnvVar{Name: "EXTRA", Value: "1"})
		services, environment, _, _ = workspaceobj.CompileWorkspaceServices(workspace)
		withServices = &workspaceobj.RuntimePodInputs{
			Runtime:            platform,
			Image:              testLinuxImage,
			RCKubeImage:        testRCKubeImage,
			Services:           services,
			ServiceEnvironment: environment,
		}
		second, err := workspaceobj.ComputeTopologyHash(workspace, withServices)
		require.NoError(t, err)
		assert.NotEqual(t, first, second, "a service sees the Workspace env, so a change takes a new runtime")

		pod, err := workspaceobj.BuildRuntimePod(workspace, withServices)
		require.NoError(t, err)
		assert.Equal(t, second, pod.Annotations[workspaceobj.WorkspaceTopologyAnnotation])
		assert.Contains(t, pod.Spec.Containers[0].Args, "--services")
		assert.Equal(t, environment, pod.Spec.Containers[0].Env)
	})

	t.Run("tracks the LXCFS directory", func(t *testing.T) {
		t.Parallel()

		workspace := &workspacesv1alpha1.Workspace{}
		resolved := &workspaceobj.RuntimePodInputs{
			Runtime: testRCPlatform(t),
			Image:   testRunnerImage,
		}

		baseHash, err := workspaceobj.ComputeTopologyHash(workspace, resolved)
		require.NoError(t, err)
		// An empty directory keeps the hash of a runtime without LXCFS, so it
		// does not replace existing runtime Pods.
		assert.Equal(t, testLinuxTopologyHash, baseHash)

		resolved.LXCFSDir = testLXCFSDir
		lxcfsHash, err := workspaceobj.ComputeTopologyHash(workspace, resolved)
		require.NoError(t, err)
		assert.NotEqual(t, baseHash, lxcfsHash, "enabling LXCFS changes the Pod volumes and the topology")
	})

	t.Run("preserves platform hashes across rc-kube upgrades", func(t *testing.T) {
		t.Parallel()

		for _, test := range []struct {
			name string
			os   corev1.OSName
			hash string
		}{
			{
				name: "LinuxMovesToTheInjectedRCKubeOnce",
				os:   corev1.Linux,
				hash: testLinuxTopologyHash,
			},
			{
				name: "WindowsIsUnchanged",
				os:   corev1.Windows,
				hash: "5a31319d94b56870d6257c8024469736996bc43f9e696acca959a46a7abfa61b",
			},
			{
				name: "DarwinIsUnchanged",
				os:   rcplatform.Darwin,
				hash: "e94864668b1789240ba822b3113994947a909c42ba790c7d830ff9beaca7f845",
			},
		} {
			t.Run(test.name, func(t *testing.T) {
				t.Parallel()

				platform, err := rcplatform.Resolve(rcplatform.Target{OS: test.os})
				require.NoError(t, err)

				workspace := &workspacesv1alpha1.Workspace{}
				resolved := &workspaceobj.RuntimePodInputs{
					Runtime: platform,
					Image:   testRunnerImage,
				}

				hash, err := workspaceobj.ComputeTopologyHash(workspace, resolved)
				require.NoError(t, err)
				assert.Equal(t, test.hash, hash)

				if test.os == corev1.Linux {
					assert.NotEqual(t, testImageRCKubeTopologyHash, hash, "replace a runtime that runs the rc-kube of its image")
				}

				resolved.RCKubeImage = "registry.example.com/rc/rc-kube:9.9.9"
				changed, err := workspaceobj.ComputeTopologyHash(workspace, resolved)
				require.NoError(t, err)
				assert.Equal(t, hash, changed, "a new controller version does not replace running Pods")
			})
		}
	})
}
