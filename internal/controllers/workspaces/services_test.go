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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	"github.com/nekomeowww/rc/internal/needypod"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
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

	t.Run("adds the needy executor and reserves its name", func(t *testing.T) {
		t.Parallel()

		workspace := serviceWorkspace()
		workspace.Spec.Needy = &workspacesv1alpha1.WorkspaceNeedy{Executor: &workspacesv1alpha1.WorkspaceNeedyExecutor{}}
		services, environment, reason, _ := workspaceobj.CompileWorkspaceServices(workspace)
		require.Empty(t, reason)
		require.Len(t, services, 2)
		service := services[1]
		assert.Equal(t, workspaceobj.NeedyExecutorServiceName, service.Name)
		assert.Equal(t, "/opt/needy/bin/needy runner serve --address tcp://needy-daemon."+testNamespace+".svc:7400 "+
			"--name ws-"+workspace.Name+" "+
			"--credential-env "+workspaceobj.NeedyCredentialVariable+" --roles executor --activity-hook /opt/rc/bin/rc-kube process touch",
			strings.Join(service.Command, " "))

		var credential *corev1.EnvVar

		for i := range environment {
			if source := environment[i].ValueFrom; source != nil && source.SecretKeyRef != nil && source.SecretKeyRef.Name == workspace.Name+"-needy-runner" {
				credential = &environment[i]
			}
		}

		require.NotNil(t, credential)
		assert.Equal(t, needypod.CredentialKey, credential.ValueFrom.SecretKeyRef.Key)

		workspace.Spec.Services[0].Name = workspaceobj.NeedyExecutorServiceName
		_, _, reason, _ = workspaceobj.CompileWorkspaceServices(workspace)
		assert.Equal(t, workspaceobj.ReasonInvalidServiceEnvironment, reason)
	})
}

func TestResolveWorkspaceServicesReportsMissingReferences(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))

	configMap := &corev1.ConfigMap{Name: "gateway", Namespace: testNamespace}
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(configMap).Build()
	reconciler := &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient}
	resolved := &workspaceobj.ResolvedWorkspace{Runtime: testRCPlatform(t)}

	_, err := reconciler.resolveWorkspaceDependencies(ctx, serviceWorkspace(), resolved)
	rej, ok := workspaceobj.AsPlanRejection(err)
	require.True(t, ok)
	assert.Equal(t, "SecretNotFound", rej.Reason, "report a missing Secret on the Workspace instead of a stuck container")
	assert.True(t, rej.Retryable)
	assert.Contains(t, rej.Message, testServiceSecret)

	secret := &corev1.Secret{Name: testServiceSecret, Namespace: testNamespace}
	require.NoError(t, kubeClient.Create(ctx, secret))
	resolved, err = reconciler.resolveWorkspaceDependencies(ctx, serviceWorkspace(), resolved)
	require.NoError(t, err)
	assert.Len(t, resolved.Services, 1)
	assert.Len(t, resolved.ServiceEnvironment, 2)
}
