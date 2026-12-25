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

package warmpoolctrl

import (
	"testing"

	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/nekomeowww/rc/internal/k8s/podspec"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
)

func TestPodLevelResourcesPlanAndSpec(t *testing.T) {
	t.Parallel()

	t.Run("places CPU and memory on pod.Spec.Resources and leaves docker sidecar uncapped", func(t *testing.T) {
		t.Parallel()

		platform, err := podspec.Resolve(podspec.Target{OS: corev1.Linux})
		require.NoError(t, err)

		pod, err := platform.WorkspacePod(podspec.WorkspacePodIntent{
			Metadata: metav1.ObjectMeta{
				Name:      "ws-plr",
				Namespace: testNamespace,
			},
			Image:             testRunnerImage,
			HomeClaim:         "ws-plr-home",
			RCKubeImage:       testRCKubeImage,
			PodLevelResources: true,
			Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("2"),
					corev1.ResourceMemory: resource.MustParse("4Gi"),
					"nvidia.com/gpu":      resource.MustParse("1"),
				},
				Limits: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("2"),
					corev1.ResourceMemory: resource.MustParse("4Gi"),
					"nvidia.com/gpu":      resource.MustParse("1"),
				},
			},
			Docker: &podspec.WorkspaceDockerPodConfig{
				Mode:  runtimedef.DockerModePrivileged,
				Image: testWarmPoolDinDImage,
				Lazy:  true,
			},
		})
		require.NoError(t, err)
		require.NotNil(t, pod.Spec.Resources)
		assert.Equal(t, resource.MustParse("2"), pod.Spec.Resources.Requests[corev1.ResourceCPU])
		assert.Equal(t, resource.MustParse("4Gi"), pod.Spec.Resources.Limits[corev1.ResourceMemory])

		// Runtime container keeps only non-resizable GPU resource.
		rt := pod.Spec.Containers[0]
		assert.NotContains(t, rt.Resources.Requests, corev1.ResourceCPU)
		assert.NotContains(t, rt.Resources.Limits, corev1.ResourceMemory)
		assert.Equal(t, resource.MustParse("1"), rt.Resources.Limits["nvidia.com/gpu"])

		// Docker native sidecar shares the Pod-level cgroup pool without static split.
		var dockerSidecar *corev1.Container

		for i := range pod.Spec.InitContainers {
			if pod.Spec.InitContainers[i].Name == podspec.DockerContainerName {
				dockerSidecar = &pod.Spec.InitContainers[i]
			}
		}

		require.NotNil(t, dockerSidecar)
		assert.Empty(t, dockerSidecar.Resources.Requests)
		assert.Empty(t, dockerSidecar.Resources.Limits)

		// Plan in-place Pod-level resize.
		desired := corev1.ResourceRequirements{
			Requests: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("4"),
				corev1.ResourceMemory: resource.MustParse("8Gi"),
			},
			Limits: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("4"),
				corev1.ResourceMemory: resource.MustParse("8Gi"),
			},
		}
		plan, found := workspaceobj.PlanPodResourceResize(pod, desired)
		require.True(t, found)
		assert.True(t, plan.PodLevel)
		assert.True(t, plan.NeedsResize)
		assert.Equal(t, resource.MustParse("4"), plan.DesiredPod.Limits[corev1.ResourceCPU])
	})
}
