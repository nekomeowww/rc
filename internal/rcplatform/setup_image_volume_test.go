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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/nekomeowww/rc/internal/lifecycle"
)

const (
	testInitializeStepName = "rc-initialize-0"
	testSetupNamespace     = "default"
)

func TestWorkspacePodSetups(t *testing.T) {
	t.Parallel()

	t.Run("mounts setups as ordered read-only image volumes", func(t *testing.T) {
		t.Parallel()

		runtime, err := Resolve(Target{OS: corev1.Linux})
		require.NoError(t, err)

		pod, err := runtime.WorkspacePod(WorkspacePodIntent{
			Metadata:    metav1.ObjectMeta{Name: "ws-setups", Namespace: testSetupNamespace},
			Image:       "registry.example.com/runner:v1",
			HomeClaim:   "ws-setups-home",
			RCKubeImage: "registry.example.com/rc-kube:v1",
			Setups: []WorkspaceSetupMount{
				{
					Name:      "py312",
					Image:     "registry.example.com/setups/py312@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
					MountPath: "/opt/rc/setups/py312",
				},
				{
					Name:      "cuda-tools",
					Image:     "registry.example.com/setups/cuda@sha256:fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210",
					MountPath: "/opt/rc/setups/cuda-tools",
					SubPath:   "opt/cuda",
				},
			},
			Initializers: []Initializer{
				{
					Name:   testInitializeStepName,
					Image:  "registry.example.com/runner:v1",
					Action: lifecycle.Action{Name: "check", Script: "echo ok"},
				},
			},
		})
		require.NoError(t, err)

		volumesByName := make(map[string]corev1.Volume, len(pod.Spec.Volumes))
		for _, volume := range pod.Spec.Volumes {
			volumesByName[volume.Name] = volume
		}
		require.Contains(t, volumesByName, "setup-0")
		require.Contains(t, volumesByName, "setup-1")
		require.NotNil(t, volumesByName["setup-0"].Image)
		assert.Equal(t, "registry.example.com/setups/py312@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", volumesByName["setup-0"].Image.Reference)
		assert.Equal(t, corev1.PullIfNotPresent, volumesByName["setup-0"].Image.PullPolicy)
		require.NotNil(t, volumesByName["setup-1"].Image)
		assert.Equal(t, "registry.example.com/setups/cuda@sha256:fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210", volumesByName["setup-1"].Image.Reference)
		assert.Equal(t, corev1.PullIfNotPresent, volumesByName["setup-1"].Image.PullPolicy)

		assertHasSetupMounts := func(mounts []corev1.VolumeMount) {
			byName := make(map[string]corev1.VolumeMount, len(mounts))
			for _, m := range mounts {
				byName[m.Name] = m
			}
			require.Contains(t, byName, "setup-0")
			assert.Equal(t, "/opt/rc/setups/py312", byName["setup-0"].MountPath)
			assert.Empty(t, byName["setup-0"].SubPath)
			assert.True(t, byName["setup-0"].ReadOnly)

			require.Contains(t, byName, "setup-1")
			assert.Equal(t, "/opt/rc/setups/cuda-tools", byName["setup-1"].MountPath)
			assert.Equal(t, "opt/cuda", byName["setup-1"].SubPath)
			assert.True(t, byName["setup-1"].ReadOnly)
		}

		// Runtime container and lifecycle initializer receive read-only setup mounts.
		assertHasSetupMounts(pod.Spec.Containers[0].VolumeMounts)
		var initStep corev1.Container
		for _, initContainer := range pod.Spec.InitContainers {
			if initContainer.Name == testInitializeStepName {
				initStep = initContainer
			}
		}
		require.Equal(t, testInitializeStepName, initStep.Name)
		assertHasSetupMounts(initStep.VolumeMounts)
	})

	t.Run("rejects setups on Darwin", func(t *testing.T) {
		t.Parallel()

		runtime, err := Resolve(Target{OS: Darwin})
		require.NoError(t, err)

		_, err = runtime.WorkspacePod(WorkspacePodIntent{
			Metadata:     metav1.ObjectMeta{Name: "ws-darwin", Namespace: testSetupNamespace},
			Image:        "registry.example.com/darwin:v1",
			HomeHostPath: "/Users/user/workspaces/ws-darwin",
			Setups: []WorkspaceSetupMount{
				{
					Name:      "py312",
					Image:     "registry.example.com/setups/py312@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
					MountPath: "/opt/rc/setups/py312",
				},
			},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "ImageVolume setups")
	})
}
