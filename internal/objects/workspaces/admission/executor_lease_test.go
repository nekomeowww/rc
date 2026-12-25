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

package admission_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspacesmodel "github.com/nekomeowww/rc/internal/objects/workspaces/admission"
)

// ROOT CAUSE:
// Executor use had no per-Actor owner or expiry, so idle retention could stop
// shared compute between tool calls. UID-scoped CAS leases keep each user's
// reservation independent and bound capacity retention after controller loss.
func TestAcquireExecutorLease(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	scheme := runtime.NewScheme()
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	workspace := &workspacesv1alpha1.Workspace{Name: "executor", Namespace: "tenant", UID: "workspace-uid"}
	actor := &workspacesv1alpha1.Actor{Name: "actor", Namespace: workspace.Namespace, UID: "actor-uid"}
	second := &workspacesv1alpha1.Actor{Name: "second", Namespace: workspace.Namespace, UID: "second-uid"}
	kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(workspace, actor, second).Build()
	until := now.Add(2 * workspacesmodel.LeaseDuration)

	admitted, err := workspacesmodel.AcquireExecutorLease(context.Background(), kube, kube, workspace, actor, now, until)
	require.NoError(t, err)
	require.True(t, admitted)
	require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(workspace), workspace))

	version := workspace.ResourceVersion
	admitted, err = workspacesmodel.AcquireExecutorLease(context.Background(), kube, kube, workspace, actor, now, until)
	require.NoError(t, err)
	require.True(t, admitted)
	require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(workspace), workspace))
	assert.Equal(t, version, workspace.ResourceVersion, "idempotent polls do not write")

	var group sync.WaitGroup

	results := make(chan error, 2)

	for _, owner := range []*workspacesv1alpha1.Actor{actor, second} {
		group.Go(func() {
			_, acquireErr := workspacesmodel.AcquireExecutorLease(context.Background(), kube, kube, workspace, owner, now.Add(workspacesmodel.LeaseDuration/2+time.Second), until)
			results <- acquireErr
		})
	}

	group.Wait()
	close(results)

	for acquireErr := range results {
		require.NoError(t, acquireErr)
	}

	require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(workspace), workspace))
	assert.Len(t, workspace.Annotations, 2)

	next, err := workspacesmodel.SweepExecutorLeases(context.Background(), kube, kube, workspace, now.Add(workspacesmodel.LeaseDuration))
	require.NoError(t, err)
	assert.True(t, next.After(now.Add(workspacesmodel.LeaseDuration)), "both leases survive renewal across the initial expiry")

	admitted, err = workspacesmodel.AcquireExecutorLease(context.Background(), kube, kube, workspace, actor, until, until.Add(time.Hour))
	require.NoError(t, err)
	assert.False(t, admitted, "a renewal cannot move the original hard deadline")

	next, err = workspacesmodel.SweepExecutorLeases(context.Background(), kube, kube, workspace, until)
	require.NoError(t, err)
	assert.True(t, next.IsZero())
	assert.Empty(t, workspace.Annotations)
}

func TestAcquireExecutorLeaseIncarnation(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Now()
	scheme := runtime.NewScheme()
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	workspace := &workspacesv1alpha1.Workspace{Name: "executor", Namespace: "tenant", UID: "original-uid"}
	actor := &workspacesv1alpha1.Actor{Name: "actor", Namespace: workspace.Namespace, UID: "actor-uid"}
	replacement := workspace.DeepCopy()
	replacement.UID = "replacement-uid"
	kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(replacement).Build()

	admitted, err := workspacesmodel.AcquireExecutorLease(context.Background(), kube, kube, workspace, actor, now, now.Add(time.Hour))
	require.NoError(t, err)
	assert.False(t, admitted, "a delete/recreate race cannot lease the replacement")

	replacement.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended
	require.NoError(t, kube.Update(ctx, replacement))

	admitted, err = workspacesmodel.AcquireExecutorLease(context.Background(), kube, kube, replacement, actor, now, now.Add(time.Hour))
	require.NoError(t, err)
	assert.False(t, admitted, "manual suspension is authoritative")

	replacement.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateRunning
	replacement.Status.RunningSince = &metav1.Time{Time: now.Add(-time.Hour)}
	replacement.Spec.MaxRunDuration = &metav1.Duration{Duration: time.Minute}
	require.NoError(t, kube.Update(ctx, replacement))

	admitted, err = workspacesmodel.AcquireExecutorLease(context.Background(), kube, kube, replacement, actor, now, now.Add(time.Hour))
	require.NoError(t, err)
	assert.False(t, admitted, "maximum run cannot be extended by an Actor")
}

func TestExecutorLeaseRenewAt(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	scheme := runtime.NewScheme()
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	workspace := &workspacesv1alpha1.Workspace{Name: "leased-executor", Namespace: "leasing", UID: "leased-workspace-uid"}
	actor := &workspacesv1alpha1.Actor{Name: "leasing-actor", Namespace: workspace.Namespace, UID: "leasing-actor-uid"}
	kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(workspace, actor).Build()

	t.Run("reports no lease before the first admission", func(t *testing.T) {
		t.Parallel()

		_, held := workspacesmodel.ExecutorLeaseRenewAt(workspace, actor.UID)
		assert.False(t, held)
	})

	t.Run("is due half a lease before it expires", func(t *testing.T) {
		t.Parallel()

		leased := workspace.DeepCopy()
		admitted, err := workspacesmodel.AcquireExecutorLease(context.Background(), kube, kube, leased, actor, now, now.Add(time.Hour))
		require.NoError(t, err)
		require.True(t, admitted)
		require.NoError(t, kube.Get(context.Background(), client.ObjectKeyFromObject(leased), leased))

		renewAt, held := workspacesmodel.ExecutorLeaseRenewAt(leased, actor.UID)
		require.True(t, held)
		assert.True(t, now.Add(workspacesmodel.LeaseDuration/2).Equal(renewAt), "renew at %s", renewAt)

		other := leased.DeepCopy()
		other.UID = "other-workspace-uid"
		_, held = workspacesmodel.ExecutorLeaseRenewAt(other, actor.UID)
		assert.False(t, held, "a replacement Workspace does not inherit the lease")
	})
}
