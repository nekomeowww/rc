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

package rcplatform

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	testResizePolicyNamespace   = "resize-ns"
	testResizePolicyRunnerImage = "resize-runner:latest"
	testResizePolicyRCKubeImage = "resize-rc-kube:latest"
)

func TestWorkspacePodResizePolicy(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	t.Run("defaults cpu and memory resize policy to NotRequired", func(t *testing.T) {
		t.Parallel()

		pod, err := runtime.WorkspacePod(WorkspacePodIntent{
			Metadata:    metav1.ObjectMeta{Name: "resize-ws", Namespace: testResizePolicyNamespace},
			Image:       testResizePolicyRunnerImage,
			HomeClaim:   "resize-ws-home",
			RCKubeImage: testResizePolicyRCKubeImage,
		})
		require.NoError(t, err)
		require.Len(t, pod.Spec.Containers, 1)
		assert.Equal(t, []corev1.ContainerResizePolicy{
			{
				ResourceName:  corev1.ResourceCPU,
				RestartPolicy: corev1.NotRequired,
			},
			{
				ResourceName:  corev1.ResourceMemory,
				RestartPolicy: corev1.NotRequired,
			},
		}, pod.Spec.Containers[0].ResizePolicy)
	})

	t.Run("preserves explicit resize policy", func(t *testing.T) {
		t.Parallel()

		custom := []corev1.ContainerResizePolicy{
			{
				ResourceName:  corev1.ResourceCPU,
				RestartPolicy: corev1.NotRequired,
			},
			{
				ResourceName:  corev1.ResourceMemory,
				RestartPolicy: corev1.RestartContainer,
			},
		}
		pod, err := runtime.WorkspacePod(WorkspacePodIntent{
			Metadata:     metav1.ObjectMeta{Name: "resize-ws", Namespace: testResizePolicyNamespace},
			Image:        testResizePolicyRunnerImage,
			HomeClaim:    "resize-ws-home",
			RCKubeImage:  testResizePolicyRCKubeImage,
			ResizePolicy: custom,
		})
		require.NoError(t, err)
		require.Len(t, pod.Spec.Containers, 1)
		assert.Equal(t, custom, pod.Spec.Containers[0].ResizePolicy)
	})
}

func TestEnvironmentPodResources(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	resources := corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("500m"),
			corev1.ResourceMemory: resource.MustParse("1Gi"),
		},
		Limits: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("2"),
			corev1.ResourceMemory: resource.MustParse("4Gi"),
		},
	}

	t.Run("applies resources and default resize policy to editor Pod", func(t *testing.T) {
		t.Parallel()

		pod, err := runtime.EnvironmentEditorPod(EditorPodIntent{
			Metadata:    metav1.ObjectMeta{Name: "py-editor", Namespace: testResizePolicyNamespace},
			Image:       testResizePolicyRunnerImage,
			HomeClaim:   "py-draft",
			RCKubeImage: testResizePolicyRCKubeImage,
			Resources:   resources,
		})
		require.NoError(t, err)
		require.Len(t, pod.Spec.Containers, 1)
		assert.Equal(t, resources, pod.Spec.Containers[0].Resources)
		assert.Equal(t, DefaultResizePolicy(nil), pod.Spec.Containers[0].ResizePolicy)
	})

	t.Run("applies resources to build apply and run containers", func(t *testing.T) {
		t.Parallel()

		intent := testBuildIntent()
		intent.Resources = resources
		intent.Capture = &BuildCapture{}
		pod, err := runtime.EnvironmentBuildPod(intent)
		require.NoError(t, err)
		require.Len(t, pod.Spec.Containers, 1)
		assert.Equal(t, resources, pod.Spec.Containers[0].Resources)

		var runContainer *corev1.Container

		for index := range pod.Spec.InitContainers {
			if pod.Spec.InitContainers[index].Name == buildRunContainerName {
				runContainer = &pod.Spec.InitContainers[index]
				break
			}
		}

		require.NotNil(t, runContainer)
		assert.Equal(t, resources, runContainer.Resources)
	})
}

func TestRuntimeClassRequiresPodRebuildForResize(t *testing.T) {
	t.Parallel()

	ptr := func(s string) *string { return &s }

	assert.False(t, RuntimeClassRequiresPodRebuildForResize(nil))
	assert.False(t, RuntimeClassRequiresPodRebuildForResize(ptr("")))
	assert.False(t, RuntimeClassRequiresPodRebuildForResize(ptr("runc")))
	assert.False(t, RuntimeClassRequiresPodRebuildForResize(ptr("gvisor")))
	assert.True(t, RuntimeClassRequiresPodRebuildForResize(ptr("kata")))
	assert.True(t, RuntimeClassRequiresPodRebuildForResize(ptr("kata-clh-runtime-rs")))
	assert.True(t, RuntimeClassRequiresPodRebuildForResize(ptr("kata-qemu")))
	assert.True(t, RuntimeClassRequiresPodRebuildForResize(ptr("  Kata-Runtime  ")))
}
