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
)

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

	// ROOT CAUSE:
	//
	// AdmitExecution read the Workspace live and then wrote it back with a
	// no-op status Update as a compare-and-swap. The Workspace controller
	// writes the same status often, so the Update lost the optimistic lock
	// again and again and the WorkspaceExec controller logged "admit
	// Workspace execution: ... the object has been modified". It also made
	// the WorkspaceExec controller a second writer of Workspace status.
	//
	// The live read is the linearization point: the WorkspaceExec is
	// persisted before it, and retention closes the fence before its live
	// scan of active executions. So either the read sees the closed fence, or
	// the scan sees the execution. AdmitExecution now writes nothing.
	t.Run("admits through a live read without writing the Workspace", func(t *testing.T) {
		t.Parallel()

		scheme, workspace, process := admissionObjects(t)
		writes := 0
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(workspace).WithObjects(workspace, process).WithInterceptorFuncs(interceptor.Funcs{
			Update: func(ctx context.Context, kubeClient client.WithWatch, object client.Object, opts ...client.UpdateOption) error {
				writes++
				return kubeClient.Update(ctx, object, opts...)
			},
			Patch: func(ctx context.Context, kubeClient client.WithWatch, object client.Object, patch client.Patch, opts ...client.PatchOption) error {
				writes++
				return kubeClient.Patch(ctx, object, patch, opts...)
			},
			SubResourceUpdate: func(ctx context.Context, kubeClient client.Client, subResource string, object client.Object, opts ...client.SubResourceUpdateOption) error {
				writes++
				return kubeClient.SubResource(subResource).Update(ctx, object, opts...)
			},
			SubResourcePatch: func(ctx context.Context, kubeClient client.Client, subResource string, object client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
				writes++
				return kubeClient.SubResource(subResource).Patch(ctx, object, patch, opts...)
			},
		}).Build()

		require.NoError(t, workspacesmodel.AdmitExecution(context.Background(), kubeClient, workspace, process))
		assert.Zero(t, writes)
	})

	t.Run("rejects once the closed fence is persisted", func(t *testing.T) {
		t.Parallel()

		scheme, workspace, process := admissionObjects(t)
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(workspace).WithObjects(workspace, process).Build()

		stale := workspace.DeepCopy()
		require.NoError(t, kubeClient.Get(context.Background(), client.ObjectKeyFromObject(workspace), workspace))
		require.NoError(t, workspacesmodel.CloseAdmission(context.Background(), kubeClient, kubeClient, workspace))

		require.ErrorIs(t, workspacesmodel.AdmitExecution(context.Background(), kubeClient, stale, process), workspacesmodel.ErrAdmissionClosed, "the live read wins over a stale copy")
	})

	t.Run("reopening cancels prepared delete and survives restart", func(t *testing.T) {
		t.Parallel()

		scheme, workspace, process := admissionObjects(t)
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(workspace).WithObjects(workspace, process).Build()
		require.NoError(t, kubeClient.Get(context.Background(), client.ObjectKeyFromObject(workspace), workspace))

		require.NoError(t, workspacesmodel.CloseAdmission(context.Background(), kubeClient, kubeClient, workspace))

		preparedDelete := client.Preconditions{UID: &workspace.UID, ResourceVersion: &workspace.ResourceVersion}
		require.ErrorIs(t, workspacesmodel.AdmitExecution(context.Background(), kubeClient, workspace, process), workspacesmodel.ErrAdmissionClosed)
		require.NoError(t, workspacesmodel.ReopenAdmission(context.Background(), kubeClient, kubeClient, workspace))
		require.NoError(t, workspacesmodel.AdmitExecution(context.Background(), kubeClient, workspace, process))
		require.True(t, apierrors.IsConflict(kubeClient.Delete(context.Background(), workspace, preparedDelete)))
	})

	t.Run("cannot retarget recreated owner", func(t *testing.T) {
		t.Parallel()

		scheme, workspace, process := admissionObjects(t)
		replacement := workspace.DeepCopy()
		replacement.UID = "replacement-uid"
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(workspace).WithObjects(replacement, process).Build()

		require.ErrorIs(t, workspacesmodel.AdmitExecution(context.Background(), kubeClient, workspace, process), workspacesmodel.ErrAdmissionOwnerChanged)

		controller := true
		process.OwnerReferences = []metav1.OwnerReference{{
			APIVersion: workspacesv1alpha1.SchemeGroupVersion.String(),
			Kind:       "Workspace",
			Name:       workspace.Name,
			UID:        workspace.UID,
			Controller: &controller,
		}}
		require.ErrorIs(t, workspacesmodel.AdmitExecution(context.Background(), kubeClient, replacement, process), workspacesmodel.ErrAdmissionOwnerChanged)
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
		require.Error(t, workspacesmodel.CloseAdmission(context.Background(), kubeClient, kubeClient, workspace), "pruned fences must never authorize automatic deletion")
	})
}
