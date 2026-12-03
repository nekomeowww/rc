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
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/nekomeowww/rc/internal/lifecycle"
)

const testIsolationNamespace = "development"

func TestWorkspacePodLifecycleSteps(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	step0Resources := corev1.ResourceRequirements{
		Limits: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("500m"),
			corev1.ResourceMemory: resource.MustParse("512Mi"),
		},
	}
	step1Resources := corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceCPU: resource.MustParse("250m"),
		},
	}

	pod, err := runtime.WorkspacePod(WorkspacePodIntent{
		Metadata:    metav1.ObjectMeta{Name: "ws-isolated", Namespace: testIsolationNamespace},
		Image:       "registry.example.com/rc-runner:v1",
		HomeClaim:   "ws-isolated-home",
		RCKubeImage: testRCKubeImage,
		WorkspaceEnvironment: []corev1.EnvVar{
			{
				Name:  "RC_WORKSPACE_ENV_MANIFEST",
				Value: "eyJlbnYiOnsiQVBQX0VOViI6ImRldiJ9fQ",
			},
		},
		Initializers: []Initializer{
			{
				Name:  testInitializeStepName,
				Image: "registry.example.com/bootstrap-helper:v1",
				Action: lifecycle.Action{
					Name:      "clone-dotfiles",
					RunPolicy: lifecycle.RunPolicyOnce,
					Script:    "echo dotfiles",
					Timeout:   2 * time.Minute,
				},
				Env: []corev1.EnvVar{
					{
						Name: "DOTFILES_TOKEN",
						ValueFrom: &corev1.EnvVarSource{
							SecretKeyRef: &corev1.SecretKeySelector{
								LocalObjectReference: corev1.LocalObjectReference{Name: "dotfiles-secret"},
								Key:                  "token",
							},
						},
					},
				},
				Volumes: []corev1.Volume{
					{
						Name: "init-0-secret-0",
						VolumeSource: corev1.VolumeSource{
							Secret: &corev1.SecretVolumeSource{SecretName: "dotfiles-secret"},
						},
					},
					{
						Name: "init-0-config-0",
						VolumeSource: corev1.VolumeSource{
							ConfigMap: &corev1.ConfigMapVolumeSource{
								LocalObjectReference: corev1.LocalObjectReference{Name: "dotfiles-cfg"},
							},
						},
					},
				},
				Mounts: []corev1.VolumeMount{
					{
						Name:      "init-0-secret-0",
						MountPath: "/run/rc/secrets/dotfiles-secret",
						ReadOnly:  true,
					},
					{
						Name:      "init-0-config-0",
						MountPath: "/run/rc/configmaps/dotfiles-cfg",
						ReadOnly:  true,
					},
				},
				Resources: step0Resources,
			},
			{
				Name:  "rc-initialize-1",
				Image: "registry.example.com/rc-runner:v1",
				Action: lifecycle.Action{
					Name:      "install-deps",
					RunPolicy: lifecycle.RunPolicyAlways,
					Command:   []string{"echo", "deps"},
					Timeout:   5 * time.Minute,
				},
				Env: []corev1.EnvVar{
					{
						Name:  "PIP_INDEX_URL",
						Value: "https://pypi.example.com/simple",
					},
				},
				Volumes: []corev1.Volume{
					{
						Name: "init-1-secret-0",
						VolumeSource: corev1.VolumeSource{
							Secret: &corev1.SecretVolumeSource{SecretName: "pypi-secret"},
						},
					},
				},
				Mounts: []corev1.VolumeMount{
					{
						Name:      "init-1-secret-0",
						MountPath: "/run/rc/secrets/pypi-secret",
						ReadOnly:  true,
					},
				},
				Resources: step1Resources,
			},
		},
	})
	require.NoError(t, err)

	containersByName := make(map[string]corev1.Container)
	for _, c := range pod.Spec.InitContainers {
		containersByName[c.Name] = c
	}
	step0, ok := containersByName[testInitializeStepName]
	require.True(t, ok)
	step1, ok := containersByName["rc-initialize-1"]
	require.True(t, ok)
	require.Len(t, pod.Spec.Containers, 1)
	runtimeContainer := pod.Spec.Containers[0]

	t.Run("uses each step's own image and resources", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, "registry.example.com/bootstrap-helper:v1", step0.Image)
		assert.Equal(t, step0Resources, step0.Resources)
		assert.Equal(t, "registry.example.com/rc-runner:v1", step1.Image)
		assert.Equal(t, step1Resources, step1.Resources)
	})

	t.Run("gives step 0 only its own env and mounts", func(t *testing.T) {
		t.Parallel()

		// Step 0 has only its own env and mounts.
		assert.True(t, hasEnvName(step0.Env, "DOTFILES_TOKEN"))
		assert.False(t, hasEnvName(step0.Env, "PIP_INDEX_URL"))
		assert.True(t, hasMountName(step0.VolumeMounts, "init-0-secret-0"))
		assert.True(t, hasMountName(step0.VolumeMounts, "init-0-config-0"))
		assert.False(t, hasMountName(step0.VolumeMounts, "init-1-secret-0"))
	})

	t.Run("gives step 1 only its own env and mounts", func(t *testing.T) {
		t.Parallel()

		// Step 1 has only its own env and mounts.
		assert.True(t, hasEnvName(step1.Env, "PIP_INDEX_URL"))
		assert.False(t, hasEnvName(step1.Env, "DOTFILES_TOKEN"))
		assert.True(t, hasMountName(step1.VolumeMounts, "init-1-secret-0"))
		assert.False(t, hasMountName(step1.VolumeMounts, "init-0-secret-0"))
		assert.False(t, hasMountName(step1.VolumeMounts, "init-0-config-0"))
	})

	t.Run("keeps step env and mounts off the runtime container", func(t *testing.T) {
		t.Parallel()

		// Main runtime container has NO step env or mounts, and keeps WorkspaceEnvironment.
		assert.False(t, hasEnvName(runtimeContainer.Env, "DOTFILES_TOKEN"))
		assert.False(t, hasEnvName(runtimeContainer.Env, "PIP_INDEX_URL"))
		assert.True(t, hasEnvName(runtimeContainer.Env, "RC_WORKSPACE_ENV_MANIFEST"))
		assert.False(t, hasMountName(runtimeContainer.VolumeMounts, "init-0-secret-0"))
		assert.False(t, hasMountName(runtimeContainer.VolumeMounts, "init-0-config-0"))
		assert.False(t, hasMountName(runtimeContainer.VolumeMounts, "init-1-secret-0"))
	})
}

func hasEnvName(envs []corev1.EnvVar, name string) bool {
	for _, env := range envs {
		if env.Name == name {
			return true
		}
	}
	return false
}

func hasMountName(mounts []corev1.VolumeMount, name string) bool {
	for _, mount := range mounts {
		if mount.Name == name {
			return true
		}
	}
	return false
}
