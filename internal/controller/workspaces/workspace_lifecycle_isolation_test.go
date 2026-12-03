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
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/rckube"
	"github.com/nekomeowww/rc/internal/rcplatform"
)

func TestResolveWorkspaceLifecycleIsolationAndValidation(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))

	optional := true
	workspace := &workspacesv1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "ws-lifecycle",
			Namespace: testNamespace,
			UID:       "ws-lifecycle-uid",
		},
		Spec: workspacesv1alpha1.WorkspaceSpec{
			Env: []corev1.EnvVar{
				{
					Name:  "APP_ENV",
					Value: "staging",
				},
				{
					Name: "RUNTIME_SECRET",
					ValueFrom: &corev1.EnvVarSource{
						SecretKeyRef: &corev1.SecretKeySelector{
							LocalObjectReference: corev1.LocalObjectReference{Name: "runtime-secret"},
							Key:                  "api-key",
						},
					},
				},
			},
			Lifecycle: &workspacesv1alpha1.WorkspaceLifecycle{
				Initialize: []workspacesv1alpha1.WorkspaceLifecycleAction{
					{
						Name:      "dotfiles",
						RunPolicy: workspacesv1alpha1.WorkspaceLifecycleRunPolicyOnce,
						Script:    "echo dotfiles",
						Timeout:   &metav1.Duration{Duration: 3 * time.Minute},
						Image:     "registry.example.com/step0:v1",
						Env: []corev1.EnvVar{
							{
								Name: "DOTFILES_TOKEN",
								ValueFrom: &corev1.EnvVarSource{
									SecretKeyRef: &corev1.SecretKeySelector{
										LocalObjectReference: corev1.LocalObjectReference{Name: "step0-env-secret"},
										Key:                  testSecretTokenKey,
									},
								},
							},
							{
								Name: "OPTIONAL_TOKEN",
								ValueFrom: &corev1.EnvVarSource{
									SecretKeyRef: &corev1.SecretKeySelector{
										LocalObjectReference: corev1.LocalObjectReference{Name: "does-not-exist"},
										Key:                  testSecretTokenKey,
										Optional:             &optional,
									},
								},
							},
						},
						SecretRefs: []workspacesv1alpha1.WorkspaceSecretReference{
							{Name: "step0-mount-secret"},
						},
						ConfigMapRefs: []workspacesv1alpha1.WorkspaceConfigMapReference{
							{Name: "step0-mount-cm"},
						},
						Resources: corev1.ResourceRequirements{
							Limits: corev1.ResourceList{
								corev1.ResourceMemory: resource.MustParse("256Mi"),
							},
						},
					},
					{
						Name:      "deps",
						RunPolicy: workspacesv1alpha1.WorkspaceLifecycleRunPolicyAlways,
						Command:   []string{"echo", "deps"},
						Env: []corev1.EnvVar{
							{
								Name: "INDEX_URL",
								ValueFrom: &corev1.EnvVarSource{
									ConfigMapKeyRef: &corev1.ConfigMapKeySelector{
										LocalObjectReference: corev1.LocalObjectReference{Name: "step1-env-cm"},
										Key:                  "url",
									},
								},
							},
						},
					},
				},
			},
		},
	}

	platform, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Linux})
	require.NoError(t, err)

	// Missing step0-env-secret must fail with SecretNotFound.
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).Build()
	reconciler := &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient}
	resolved := &resolvedWorkspace{
		runtime:     platform,
		image:       testLinuxImage,
		rcKubeImage: testRCKubeImage,
	}
	reason, message, err := reconciler.resolveWorkspaceLifecycleInitialize(ctx, workspace, resolved)
	require.NoError(t, err)
	assert.Equal(t, "SecretNotFound", reason)
	assert.Contains(t, message, "step0-env-secret")

	// Create all step dependencies + runtime-secret.
	require.NoError(t, kubeClient.Create(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "step0-env-secret", Namespace: testNamespace}}))
	require.NoError(t, kubeClient.Create(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "step0-mount-secret", Namespace: testNamespace}}))
	require.NoError(t, kubeClient.Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "step0-mount-cm", Namespace: testNamespace}}))
	require.NoError(t, kubeClient.Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "step1-env-cm", Namespace: testNamespace}}))
	require.NoError(t, kubeClient.Create(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "runtime-secret", Namespace: testNamespace}}))

	resolved = &resolvedWorkspace{
		runtime:       platform,
		image:         testLinuxImage,
		homeClaimName: "ws-lifecycle-home",
		rcKubeImage:   testRCKubeImage,
	}
	reason, message, err = reconciler.resolveWorkspaceLifecycleInitialize(ctx, workspace, resolved)
	require.NoError(t, err)
	require.Empty(t, reason, message)

	reason, message, err = reconciler.resolveWorkspaceEnvironment(ctx, workspace, resolved)
	require.NoError(t, err)
	require.Empty(t, reason, message)

	pod, err := workspaceRuntimePod(workspace, resolved)
	require.NoError(t, err)

	initByName := make(map[string]corev1.Container)
	for _, c := range pod.Spec.InitContainers {
		initByName[c.Name] = c
	}
	step0 := initByName["rc-initialize-0"]
	step1 := initByName["rc-initialize-1"]
	runtimeContainer := pod.Spec.Containers[0]

	assert.Equal(t, "registry.example.com/step0:v1", step0.Image)
	assert.Equal(t, testLinuxImage, step1.Image)
	assert.Equal(t, resource.MustParse("256Mi"), step0.Resources.Limits[corev1.ResourceMemory])

	// Strict step secret/configMap/env isolation.
	assert.Contains(t, envVarNames(step0.Env), "DOTFILES_TOKEN")
	assert.NotContains(t, envVarNames(step0.Env), "INDEX_URL")
	assert.Contains(t, volumeMountNames(step0.VolumeMounts), "init-0-secret-0")
	assert.Contains(t, volumeMountNames(step0.VolumeMounts), "init-0-config-0")

	assert.Contains(t, envVarNames(step1.Env), "INDEX_URL")
	assert.NotContains(t, envVarNames(step1.Env), "DOTFILES_TOKEN")
	assert.NotContains(t, volumeMountNames(step1.VolumeMounts), "init-0-secret-0")
	assert.NotContains(t, volumeMountNames(step1.VolumeMounts), "init-0-config-0")

	assert.NotContains(t, envVarNames(runtimeContainer.Env), "DOTFILES_TOKEN")
	assert.NotContains(t, envVarNames(runtimeContainer.Env), "INDEX_URL")
	assert.NotContains(t, volumeMountNames(runtimeContainer.VolumeMounts), "init-0-secret-0")
	assert.NotContains(t, volumeMountNames(runtimeContainer.VolumeMounts), "init-0-config-0")
	assert.Contains(t, envVarNames(runtimeContainer.Env), rckube.WorkspaceEnvManifestVar)
	assert.Contains(t, envVarNames(runtimeContainer.Env), rckube.WorkspaceEnvPrefix+"0")
}

func TestWorkspaceTopologyHashLifecycleSteps(t *testing.T) {
	t.Parallel()

	platform, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Linux})
	require.NoError(t, err)
	resolved := &resolvedWorkspace{runtime: platform, image: testLinuxImage}

	base := &workspacesv1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "ws-topo", Namespace: testNamespace},
		Spec: workspacesv1alpha1.WorkspaceSpec{
			Lifecycle: &workspacesv1alpha1.WorkspaceLifecycle{
				Initialize: []workspacesv1alpha1.WorkspaceLifecycleAction{
					{
						Name:      "step-a",
						RunPolicy: workspacesv1alpha1.WorkspaceLifecycleRunPolicyOnce,
						Script:    "echo hi",
						Timeout:   &metav1.Duration{Duration: 5 * time.Minute},
					},
				},
			},
		},
	}
	baseHash, err := workspaceTopologyHash(base, resolved)
	require.NoError(t, err)

	mutations := []struct {
		name   string
		mutate func(*workspacesv1alpha1.WorkspaceLifecycleAction)
	}{
		{
			name: "runPolicy",
			mutate: func(a *workspacesv1alpha1.WorkspaceLifecycleAction) {
				a.RunPolicy = workspacesv1alpha1.WorkspaceLifecycleRunPolicyAlways
			},
		},
		{
			name: "timeout",
			mutate: func(a *workspacesv1alpha1.WorkspaceLifecycleAction) {
				a.Timeout = &metav1.Duration{Duration: 15 * time.Minute}
			},
		},
		{
			name:   "image",
			mutate: func(a *workspacesv1alpha1.WorkspaceLifecycleAction) { a.Image = "registry.example.com/custom:v2" },
		},
		{
			name: "env",
			mutate: func(a *workspacesv1alpha1.WorkspaceLifecycleAction) {
				a.Env = []corev1.EnvVar{{Name: "FOO", Value: "bar"}}
			},
		},
		{
			name: "secretRefs",
			mutate: func(a *workspacesv1alpha1.WorkspaceLifecycleAction) {
				a.SecretRefs = []workspacesv1alpha1.WorkspaceSecretReference{{Name: "sec"}}
			},
		},
		{
			name: "configMapRefs",
			mutate: func(a *workspacesv1alpha1.WorkspaceLifecycleAction) {
				a.ConfigMapRefs = []workspacesv1alpha1.WorkspaceConfigMapReference{{Name: "cm"}}
			},
		},
		{
			name: "resources",
			mutate: func(a *workspacesv1alpha1.WorkspaceLifecycleAction) {
				a.Resources = corev1.ResourceRequirements{
					Limits: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1")},
				}
			},
		},
	}

	for _, tc := range mutations {
		t.Run("changes with the step's "+tc.name, func(t *testing.T) {
			t.Parallel()

			ws := base.DeepCopy()
			tc.mutate(&ws.Spec.Lifecycle.Initialize[0])
			mutatedHash, err := workspaceTopologyHash(ws, resolved)
			require.NoError(t, err)
			assert.NotEqual(t, baseHash, mutatedHash, "mutating lifecycle step %s must update topology hash", tc.name)
		})
	}
}

func envVarNames(envs []corev1.EnvVar) []string {
	names := make([]string, 0, len(envs))
	for _, env := range envs {
		names = append(names, env.Name)
	}
	return names
}

func volumeMountNames(mounts []corev1.VolumeMount) []string {
	names := make([]string, 0, len(mounts))
	for _, mount := range mounts {
		names = append(names, mount.Name)
	}
	return names
}
