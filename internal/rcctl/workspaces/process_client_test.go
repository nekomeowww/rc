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
	"strconv"
	"testing"

	workspacesmodel "github.com/nekomeowww/rc/internal/models/workspaces"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

func TestResultErrorRejectsEveryNonSuccessTerminalPhase(t *testing.T) {
	t.Parallel()

	for _, phase := range []workspacesv1alpha1.WorkspaceExecPhase{
		workspacesv1alpha1.WorkspaceExecPhaseFailed,
		workspacesv1alpha1.WorkspaceExecPhaseStopped,
		workspacesv1alpha1.WorkspaceExecPhaseLost,
	} {
		process := &workspacesv1alpha1.WorkspaceExec{Status: workspacesv1alpha1.WorkspaceExecStatus{Phase: phase}}
		require.Error(t, ResultError(process), "phase %s must fail a foreground command", phase)
	}

	require.NoError(t, ResultError(&workspacesv1alpha1.WorkspaceExec{Status: workspacesv1alpha1.WorkspaceExecStatus{Phase: workspacesv1alpha1.WorkspaceExecPhaseSucceeded}}))
}

func TestProcessClientRejectsDeletingOrFencedOwnerBeforeCreatingResources(t *testing.T) {
	t.Parallel()

	for _, deleting := range []bool{false, true} {
		t.Run(strconv.FormatBool(deleting), func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			scheme := runtime.NewScheme()
			require.NoError(t, corev1.AddToScheme(scheme))
			require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

			workspace := &workspacesv1alpha1.Workspace{Name: "owner", Namespace: "development", UID: "owner-uid"}

			if deleting {
				stamp := metav1.Now()
				workspace.DeletionTimestamp = &stamp
				workspace.Finalizers = []string{"test-delete-protection"}
			} else {
				workspace.Status.ExecutionAdmissionClosed = true
			}

			kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(workspace).Build()
			processClient := &ProcessClient{Kube: kubeClient}
			_, err := processClient.Start(ctx, ProcessStartRequest{Namespace: workspace.Namespace, Target: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: workspace.Name}, Command: []string{"true"}, Environment: map[string]string{"ADMISSION_TEST": "fixture"}})
			require.ErrorIs(t, err, workspacesmodel.ErrAdmissionClosed)

			processes := new(workspacesv1alpha1.WorkspaceExecList)
			require.NoError(t, kubeClient.List(ctx, processes))
			require.Empty(t, processes.Items)

			secrets := new(corev1.SecretList)
			require.NoError(t, kubeClient.List(ctx, secrets))
			require.Empty(t, secrets.Items)
		})
	}
}

func TestProcessClientStart(t *testing.T) {
	t.Parallel()

	t.Run("labels the environment Secret for the manager Secret cache", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := runtime.NewScheme()
		require.NoError(t, corev1.AddToScheme(scheme))
		require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

		workspace := &workspacesv1alpha1.Workspace{Name: "owner", Namespace: "development", UID: "owner-uid"}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(workspace).Build()
		processClient := &ProcessClient{Kube: kubeClient}

		_, err := processClient.Start(ctx, ProcessStartRequest{
			Namespace: workspace.Namespace,
			Target: workspacesv1alpha1.WorkspaceExecTargetReference{
				Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
				Name: workspace.Name,
			},
			Command: []string{
				"env",
			},
			Environment: map[string]string{
				"EXAMPLE_VARIABLE": "value",
			},
		})
		require.NoError(t, err)

		secrets := new(corev1.SecretList)
		require.NoError(t, kubeClient.List(ctx, secrets))
		require.Len(t, secrets.Items, 1)
		require.Equal(t, "workspaceexec", secrets.Items[0].Labels[metadata.LabelSecretConsumer])
	})
}
