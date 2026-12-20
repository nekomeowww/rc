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
	stderrors "errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	testServiceName     = "agent"
	testServiceSecret   = "agent-token"
	testServiceCommand  = "device-agent"
	testServiceVariable = "TOKEN"
	testModeVariable    = "MODE"
	testServiceArgument = "--gateway"
)

func serviceWorkspace() *workspacesv1alpha1.Workspace {
	return &workspacesv1alpha1.Workspace{
		Name: "device", Namespace: testNamespace, UID: "device-uid",
		Spec: workspacesv1alpha1.WorkspaceSpec{
			DefaultWorkingDirectory: "/workspace/app",
			Env: []corev1.EnvVar{
				{
					Name:  testModeVariable,
					Value: "inherited",
				},
				{
					Name: testServiceVariable,
					ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
						Name: testServiceSecret,
						Key:  "token",
					}},
				},
			},
			Services: []workspacesv1alpha1.WorkspaceService{
				{
					Name:    testServiceName,
					Command: []string{testServiceCommand, testServiceArgument},
					Env: []corev1.EnvVar{
						{
							Name:  testModeVariable,
							Value: "service",
						},
						{
							Name: "GATEWAY",
							ValueFrom: &corev1.EnvVarSource{ConfigMapKeyRef: &corev1.ConfigMapKeySelector{
								Name: "gateway",
								Key:  "url",
							}},
						},
					},
				},
			},
		},
	}
}

func TestCompileWorkspaceServices(t *testing.T) {
	t.Parallel()

	t.Run("inherits the Workspace environment", func(t *testing.T) {
		t.Parallel()

		workspace := serviceWorkspace()

		services, environment, reason, _ := workspaceobj.CompileWorkspaceServices(workspace)

		require.Empty(t, reason)
		require.Len(t, services, 1)
		assert.Equal(t, processruntime.Service{
			Name:             testServiceName,
			Command:          []string{testServiceCommand, testServiceArgument},
			WorkingDirectory: "/workspace/app",
			Environment:      map[string]string{testModeVariable: "service"},
			EnvironmentFrom: map[string]string{
				"GATEWAY":           processruntime.ServiceEnvironmentPrefix + "0",
				testServiceVariable: processruntime.ServiceEnvironmentPrefix + "1",
			},
		}, services[0], "the service env overrides the Workspace env, as a WorkspaceExec env does")
		require.Len(t, environment, 2)
		assert.Equal(t, processruntime.ServiceEnvironmentPrefix+"1", environment[1].Name)
		assert.Equal(t, testServiceSecret, environment[1].ValueFrom.SecretKeyRef.Name, "Kubernetes reads the Secret; rc never copies its value")

		again, _, _, _ := workspaceobj.CompileWorkspaceServices(workspace)
		assert.Equal(t, services, again, "the compiled form is deterministic because it is hashed")
	})

	t.Run("rejects field references", func(t *testing.T) {
		t.Parallel()

		workspace := serviceWorkspace()
		workspace.Spec.Env = append(workspace.Spec.Env, corev1.EnvVar{
			Name:      "NODE",
			ValueFrom: &corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{FieldPath: "spec.nodeName"}},
		})

		_, _, reason, message := workspaceobj.CompileWorkspaceServices(workspace)

		assert.Equal(t, workspaceobj.ReasonInvalidServiceEnvironment, reason, "a WorkspaceExec cannot read field references either")
		assert.Contains(t, message, "NODE")
	})
}

func TestResolveWorkspaceServices(t *testing.T) {
	t.Parallel()

	t.Run("reports missing references", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := runtime.NewScheme()
		require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))
		require.NoError(t, corev1.AddToScheme(scheme))

		configMap := &corev1.ConfigMap{Name: "gateway", Namespace: testNamespace}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(configMap).Build()
		reconciler := &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Config: newTestManagerConfigStore(t)}
		ws := serviceWorkspace()
		resolved := &workspaceobj.ResolvedWorkspace{
			ManagerConfig: resolveTestWorkspaceConfig(t, reconciler, ctx, ws),
		}

		err := reconciler.resolveWorkspaceServices(ctx, ws, resolved)
		rej, ok := stderrors.AsType[*reconcilex.ConditionError](err)
		require.True(t, ok)
		assert.Equal(t, "SecretNotFound", rej.Reason, "report a missing Secret on the Workspace instead of a stuck container")
		assert.Positive(t, rej.RequeueAfter)
		assert.Contains(t, rej.Message, testServiceSecret)

		secret := &corev1.Secret{Name: testServiceSecret, Namespace: testNamespace}
		require.NoError(t, kubeClient.Create(ctx, secret))
		require.NoError(t, reconciler.resolveWorkspaceServices(ctx, ws, resolved))
		assert.Len(t, resolved.Services, 1)
		assert.Len(t, resolved.ServiceEnvironment, 2)
	})
}

func TestWorkspaceTopologyTracksServices(t *testing.T) {
	t.Parallel()

	platform, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Linux})
	require.NoError(t, err)

	workspace := serviceWorkspace()
	workspace.Spec.Services = nil
	plain := &workspaceobj.ResolvedWorkspace{Runtime: platform, Image: testLinuxImage}
	withoutServices, err := workspaceobj.ComputeTopologyHash(workspace, plain)
	require.NoError(t, err)

	workspace.Spec.Env = append(workspace.Spec.Env, corev1.EnvVar{Name: "EXTRA", Value: "1"})
	changedEnv, err := workspaceobj.ComputeTopologyHash(workspace, plain)
	require.NoError(t, err)
	assert.Equal(t, withoutServices, changedEnv, "without services, env is read per execution and needs no new runtime")

	workspace = serviceWorkspace()
	services, environment, _, _ := workspaceobj.CompileWorkspaceServices(workspace)
	withServices := &workspaceobj.ResolvedWorkspace{Runtime: platform, Image: testLinuxImage, Services: services, ServiceEnvironment: environment}
	first, err := workspaceobj.ComputeTopologyHash(workspace, withServices)
	require.NoError(t, err)
	assert.NotEqual(t, withoutServices, first, "adding a service takes a new runtime")

	workspace.Spec.Env = append(workspace.Spec.Env, corev1.EnvVar{Name: "EXTRA", Value: "1"})
	services, environment, _, _ = workspaceobj.CompileWorkspaceServices(workspace)
	withServices = &workspaceobj.ResolvedWorkspace{
		Runtime:            platform,
		Image:              testLinuxImage,
		Services:           services,
		ServiceEnvironment: environment,
		RCKubeImage:        testRCKubeImage,
	}
	second, err := workspaceobj.ComputeTopologyHash(workspace, withServices)
	require.NoError(t, err)
	assert.NotEqual(t, first, second, "a service sees the Workspace env, so a change takes a new runtime")

	pod, err := workspaceobj.BuildRuntimePod(workspace, withServices)
	require.NoError(t, err)
	assert.Equal(t, second, pod.Annotations[workspaceobj.WorkspaceTopologyAnnotation])
	assert.Contains(t, pod.Spec.Containers[0].Args, "--services")
	assert.Equal(t, environment, pod.Spec.Containers[0].Env)
}
