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
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
)

// TestWorkspaceStatusObservesTheGenerationItReconciled changes the spec while
// a reconcile runs, as `rcctl workspace mount` does, and expects the status
// to describe the generation the reconcile read: a client waiting for the new
// generation must not take a status computed from the old spec as its own.
func TestWorkspaceStatusObservesTheGenerationItReconciled(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)
	workspace := lifecycleWorkspace(now)
	workspace.Generation = 7
	workspace.Spec.Environments = []workspacesv1alpha1.WorkspaceEnvironmentReference{{Name: "missing"}}
	scheme := runtime.NewScheme()
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))
	require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	base := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&workspacesv1alpha1.Workspace{}).
		WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
		WithObjects(workspace).Build()
	reads := 0
	kubeClient := interceptor.NewClient(base, interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
		err := c.Get(ctx, key, obj, opts...)
		if err != nil {
			return err
		}

		if read, ok := obj.(*workspacesv1alpha1.Workspace); ok {
			reads++
			if reads == 1 {
				// The reconcile reads the spec before the mount was added.
				read.Generation = 6
			}
		}

		return nil
	}})
	reconciler := &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient}

	_, err := reconciler.Reconcile(context.Background(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
	require.NoError(t, err)

	persisted := new(workspacesv1alpha1.Workspace)
	require.NoError(t, base.Get(context.Background(), client.ObjectKeyFromObject(workspace), persisted))
	assert.Equal(t, int64(6), persisted.Status.ObservedGeneration, "the status describes the spec the reconcile read")
	ready := meta.FindStatusCondition(persisted.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
	require.NotNil(t, ready)
	assert.Equal(t, int64(6), ready.ObservedGeneration)
	assert.False(t, conditions.ReadyAtGeneration(persisted.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady, 7, persisted.Status.ObservedGeneration),
		"a client waiting for generation 7 keeps waiting")
}
