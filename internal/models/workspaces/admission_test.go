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

package workspaces_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspacesmodel "github.com/nekomeowww/rc/internal/models/workspaces"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

func newSession(cl client.Client) reconcilex.Session {
	return reconcilex.NewSession(
		context.Background(),
		reconcilex.NewKube(cl, reconcilex.WithLiveReader(cl)),
	)
}

func admissionObjects(t *testing.T) (*runtime.Scheme, *workspacesv1alpha1.Workspace, *workspacesv1alpha1.WorkspaceExec) {
	t.Helper()

	scheme := runtime.NewScheme()
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	workspace := &workspacesv1alpha1.Workspace{Name: "dev", Namespace: "development", UID: "workspace-uid"}
	process := &workspacesv1alpha1.WorkspaceExec{
		Name:       "command",
		Namespace:  workspace.Namespace,
		UID:        "execution-uid",
		Finalizers: []string{"workspaces.rc.ayaka.io/workspace-exec"},
		Spec: workspacesv1alpha1.WorkspaceExecSpec{
			TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
				Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
				Name: workspace.Name,
			},
			Command: []string{"true"},
		},
	}

	return scheme, workspace, process
}

func TestAdmission(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE: reading an open owner is not admission. Closure must win against
	// the conditional write even when it occurs after that read.
	t.Run("conflicts with closure after read", func(t *testing.T) {
		t.Parallel()

		scheme, workspace, process := admissionObjects(t)
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(workspace).WithObjects(workspace, process).WithInterceptorFuncs(interceptor.Funcs{
			SubResourceUpdate: func(ctx context.Context, kubeClient client.Client, subResource string, object client.Object, opts ...client.SubResourceUpdateOption) error {
				current := new(workspacesv1alpha1.Workspace)
				require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(workspace), current))
				require.NoError(t, workspacesmodel.CloseAdmission(reconcilex.NewSession(ctx, reconcilex.NewKube(kubeClient, reconcilex.WithLiveReader(kubeClient))), current))

				return kubeClient.SubResource(subResource).Update(ctx, object, opts...)
			},
		}).Build()

		err := workspacesmodel.AdmitExecution(newSession(kubeClient), workspace, process)
		require.True(t, apierrors.IsConflict(err), "%v", err)

		current := new(workspacesv1alpha1.Workspace)
		require.NoError(t, kubeClient.Get(context.Background(), client.ObjectKeyFromObject(workspace), current))
		assert.True(t, current.Status.ExecutionAdmissionClosed)
	})

	t.Run("reopening cancels prepared delete and survives restart", func(t *testing.T) {
		t.Parallel()

		scheme, workspace, process := admissionObjects(t)
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(workspace).WithObjects(workspace, process).Build()
		require.NoError(t, kubeClient.Get(context.Background(), client.ObjectKeyFromObject(workspace), workspace))

		session := newSession(kubeClient)
		require.NoError(t, workspacesmodel.CloseAdmission(session, workspace))

		preparedDelete := client.Preconditions{UID: &workspace.UID, ResourceVersion: &workspace.ResourceVersion}
		require.ErrorIs(t, workspacesmodel.AdmitExecution(session, workspace, process), workspacesmodel.ErrAdmissionClosed)
		require.NoError(t, workspacesmodel.ReopenAdmission(session, workspace))
		require.NoError(t, workspacesmodel.AdmitExecution(session, workspace, process))
		require.True(t, apierrors.IsConflict(kubeClient.Delete(context.Background(), workspace, preparedDelete)))
	})

	t.Run("cannot retarget recreated owner", func(t *testing.T) {
		t.Parallel()

		scheme, workspace, process := admissionObjects(t)
		replacement := workspace.DeepCopy()
		replacement.UID = "replacement-uid"
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(workspace).WithObjects(replacement, process).Build()
		session := newSession(kubeClient)

		require.ErrorIs(t, workspacesmodel.AdmitExecution(session, workspace, process), workspacesmodel.ErrAdmissionOwnerChanged)

		controller := true
		process.OwnerReferences = []metav1.OwnerReference{{
			APIVersion: workspacesv1alpha1.SchemeGroupVersion.String(),
			Kind:       "Workspace",
			Name:       workspace.Name,
			UID:        workspace.UID,
			Controller: &controller,
		}}
		require.ErrorIs(t, workspacesmodel.AdmitExecution(session, replacement, process), workspacesmodel.ErrAdmissionOwnerChanged)
	})

	t.Run("close fails when server does not persist fence", func(t *testing.T) {
		t.Parallel()

		scheme, workspace, _ := admissionObjects(t)
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(workspace).WithObjects(workspace).WithInterceptorFuncs(interceptor.Funcs{
			SubResourcePatch: func(ctx context.Context, kubeClient client.Client, subResource string, object client.Object, _ client.Patch, _ ...client.SubResourcePatchOption) error {
				persisted := object.DeepCopyObject().(*workspacesv1alpha1.Workspace)
				persisted.Status.ExecutionAdmissionClosed = false

				return kubeClient.SubResource(subResource).Update(ctx, persisted)
			},
		}).Build()
		require.NoError(t, kubeClient.Get(context.Background(), client.ObjectKeyFromObject(workspace), workspace))
		require.Error(t, workspacesmodel.CloseAdmission(newSession(kubeClient), workspace), "pruned fences must never authorize automatic deletion")
	})
}
