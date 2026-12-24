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

package execctrl

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/testutil/workspacetest"
)

func TestWorkspaceExecTargetOwnership(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// observeWorkspaceTarget accepted any Pod named by the Workspace's
	// status.podName. When the runtime Pod was gone and an unrelated Pod with
	// the same name appeared before the Workspace status caught up, the
	// execution claimed that Pod's UID, and the live UID check before Start
	// confirmed the unrelated Pod itself. The command and its credentials
	// went to a Pod the Workspace does not own.
	//
	// The target Pod must now be controlled by the target Workspace, as the
	// Environment editor Pod already must be by its Environment.
	t.Run("does not start in a Pod the Workspace does not control", func(t *testing.T) {
		t.Parallel()

		f := newExecFixture(t, nil)
		require.NoError(t, f.base.Delete(f.ctx, f.pod))
		unrelated := &corev1.Pod{
			Name:      f.pod.Name,
			Namespace: f.pod.Namespace,
			UID:       "unrelated-pod-uid",
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
			},
		}
		require.NoError(t, f.base.Create(f.ctx, unrelated))

		f.reconcile(t)

		got := f.get(t)
		assert.Zero(t, f.runtime.starts, "never start in a Pod the Workspace does not control")
		assert.Empty(t, got.Status.RuntimePodUID)
		requireCondition(t, got, ConditionTargetReady, metav1.ConditionFalse, ReasonTargetNotReady)
	})
}

func TestResolveTarget(t *testing.T) {
	t.Parallel()

	t.Run("reports TargetNotFound when the target Workspace does not exist", func(t *testing.T) {
		t.Parallel()

		scheme := workspacetest.NewScheme(t)
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).Build()

		process := &workspacesv1alpha1.WorkspaceExec{
			Name:      "exec-missing",
			Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
					Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
					Name: "missing-ws",
				},
			},
		}

		readiness, err := ObserveTarget(t.Context(), kubeClient, process)
		require.NoError(t, err)
		assert.False(t, readiness.Ready)
		assert.Equal(t, reasonTargetNotFound, readiness.Reason)
	})

	t.Run("resolves Environment target with agent and generic credentials without workspace allowlist", func(t *testing.T) {
		t.Parallel()

		scheme := workspacetest.NewScheme(t)
		env := &workspacesv1alpha1.WorkspaceEnvironment{
			Name:       "my-env",
			Namespace:  testNamespace,
			UID:        "env-uid",
			Generation: 1,
			Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
				ObservedGeneration:     1,
				CurrentVolumeClaimName: "my-env-current-1",
				EditorPodName:          "my-env-editor",
				Conditions: []metav1.Condition{
					{
						Type:               workspacesv1alpha1.WorkspaceEnvironmentConditionReady,
						Status:             metav1.ConditionTrue,
						ObservedGeneration: 1,
					},
					{
						Type:               workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady,
						Status:             metav1.ConditionTrue,
						ObservedGeneration: 1,
					},
				},
			},
		}
		editor := &corev1.Pod{
			Name:      "my-env-editor",
			Namespace: testNamespace,
			UID:       "editor-uid",
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				Conditions: []corev1.PodCondition{
					{
						Type:   corev1.PodReady,
						Status: corev1.ConditionTrue,
					},
				},
			},
		}
		require.NoError(t, controllerutil.SetControllerReference(env, editor, scheme))

		agentCred := &configsv1alpha1.AgentCredential{
			Name:      "codex-auth",
			Namespace: testNamespace,
			Spec: configsv1alpha1.AgentCredentialSpec{
				Agent: "codex",
				SecretKeyRef: configsv1alpha1.SecretKeyReference{
					Name: "codex-secret",
					Key:  "auth.json",
				},
			},
		}
		secret := &corev1.Secret{
			Name:      "codex-secret",
			Namespace: testNamespace,
			Data: map[string][]byte{
				"auth.json": []byte(`{"token":"abc"}`),
			},
		}
		process := &workspacesv1alpha1.WorkspaceExec{
			Name:      "env-exec",
			Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
					Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment,
					Name: env.Name,
				},
				AgentType: "codex",
				AgentCredentialRef: &workspacesv1alpha1.LocalReference{
					Name: agentCred.Name,
				},
			},
		}

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(env, editor, agentCred, secret).
			Build()
		readiness, err := ObserveTarget(t.Context(), kubeClient, process)
		require.NoError(t, err)
		require.True(t, readiness.Ready, readiness.Message)

		target, err := resolveStartTarget(t.Context(), startReaders{objects: kubeClient, secrets: kubeClient}, process, &readiness)
		require.NoError(t, err)
		assert.Nil(t, target.Workspace)
		assert.Equal(t, "editor-uid", target.PodUID)
		require.NotNil(t, target.AgentProfile)
		assert.Equal(t, "codex-auth", target.AgentProfile.Credential)
		assert.JSONEq(t, `{"token":"abc"}`, string(target.Credentials["agent/auth.json"]))
	})
}

func TestCheckOriginalPod(t *testing.T) {
	t.Parallel()

	t.Run("reports RuntimeReplaced when Pod UID changes", func(t *testing.T) {
		t.Parallel()

		pod := &corev1.Pod{
			Name:      "ws-pod",
			Namespace: testNamespace,
			UID:       types.UID("new-uid"),
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
			},
		}
		process := &workspacesv1alpha1.WorkspaceExec{
			Name:      "exec-1",
			Namespace: testNamespace,
			Status: workspacesv1alpha1.WorkspaceExecStatus{
				RuntimePodName: "ws-pod",
				RuntimePodUID:  "old-uid",
			},
		}

		loss := checkOriginalPod(process, pod)
		require.NotNil(t, loss)
		assert.Equal(t, reasonRuntimeReplaced, loss.reason)
	})
}
