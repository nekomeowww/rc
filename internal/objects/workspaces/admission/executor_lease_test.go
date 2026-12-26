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
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspacesmodel "github.com/nekomeowww/rc/internal/objects/workspaces/admission"
)

const (
	testExecutorName      = "executor"
	testExecutorNamespace = "tenant"
	testActorName         = "actor"
	testActorUID          = "actor-uid"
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

	workspace := &workspacesv1alpha1.Workspace{Name: testExecutorName, Namespace: testExecutorNamespace, UID: testWorkspaceUID}
	actor := &workspacesv1alpha1.Actor{Name: testActorName, Namespace: workspace.Namespace, UID: testActorUID}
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

	workspace := &workspacesv1alpha1.Workspace{Name: testExecutorName, Namespace: testExecutorNamespace, UID: "original-uid"}
	actor := &workspacesv1alpha1.Actor{Name: testActorName, Namespace: workspace.Namespace, UID: testActorUID}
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

// ROOT CAUSE:
//
// AcquireExecutorLease mutated its captured until parameter inside the
// retry.RetryOnConflict closure when clamping against MaxRunDuration or an
// existing lease. When the first Patch conflicted because the Workspace's
// MaxRunDuration was concurrently extended or removed, the retry reused the
// stale clamped until from the first attempt and permanently truncated the
// persisted lease deadline.
//
// Each retry attempt now computes its effective deadline from the original
// until argument.
func TestAcquireExecutorLeaseConflictRetry(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	scheme := runtime.NewScheme()
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	workspace := &workspacesv1alpha1.Workspace{
		Name:      testExecutorName,
		Namespace: testExecutorNamespace,
		UID:       testWorkspaceUID,
		Spec: workspacesv1alpha1.WorkspaceSpec{
			MaxRunDuration: &metav1.Duration{Duration: 5 * time.Minute},
		},
		Status: workspacesv1alpha1.WorkspaceStatus{
			RunningSince: &metav1.Time{Time: now},
		},
	}
	actor := &workspacesv1alpha1.Actor{
		Name:      testActorName,
		Namespace: workspace.Namespace,
		UID:       testActorUID,
	}

	base := fake.NewClientBuilder().WithScheme(scheme).WithObjects(workspace, actor).Build()
	conflicted := false
	kube := interceptor.NewClient(base, interceptor.Funcs{
		Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			if !conflicted {
				conflicted = true

				var latest workspacesv1alpha1.Workspace
				require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(workspace), &latest))
				latest.Spec.MaxRunDuration = nil
				require.NoError(t, c.Update(ctx, &latest))

				return apierrors.NewConflict(schema.GroupResource{Group: workspacesv1alpha1.GroupVersion.Group, Resource: "workspaces"}, workspace.Name, errors.New("modified"))
			}

			return c.Patch(ctx, obj, patch, opts...)
		},
	})

	until := now.Add(time.Hour)
	admitted, err := workspacesmodel.AcquireExecutorLease(ctx, kube, kube, workspace, actor, now, until)
	require.NoError(t, err)
	require.True(t, admitted)
	require.True(t, conflicted)

	// Past the stale 5-minute MaxRunDuration that was cleared before retry,
	// renewing the lease must still be admitted up to the original 1-hour until.
	admitted, err = workspacesmodel.AcquireExecutorLease(ctx, base, base, workspace, actor, now.Add(10*time.Minute), until)
	require.NoError(t, err)
	assert.True(t, admitted, "a conflict retry must not persist the stale MaxRunDuration clamp")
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

		_, held := workspacesmodel.ExecutorLeaseRenewAt(workspace, actor.UID, now)
		assert.False(t, held)
	})

	t.Run("is due half a lease before it expires", func(t *testing.T) {
		t.Parallel()

		leased := workspace.DeepCopy()
		admitted, err := workspacesmodel.AcquireExecutorLease(context.Background(), kube, kube, leased, actor, now, now.Add(time.Hour))
		require.NoError(t, err)
		require.True(t, admitted)
		require.NoError(t, kube.Get(context.Background(), client.ObjectKeyFromObject(leased), leased))

		renewAt, held := workspacesmodel.ExecutorLeaseRenewAt(leased, actor.UID, now)
		require.True(t, held)
		assert.True(t, now.Add(workspacesmodel.LeaseDuration/2).Equal(renewAt), "renew at %s", renewAt)

		other := leased.DeepCopy()
		other.UID = "other-workspace-uid"
		_, held = workspacesmodel.ExecutorLeaseRenewAt(other, actor.UID, now)
		assert.False(t, held, "a replacement Workspace does not inherit the lease")
	})

	t.Run("is due immediately when a long lease extends past LeaseDuration", func(t *testing.T) {
		t.Parallel()

		longWorkspace := workspace.DeepCopy()
		longWorkspace.Name = "long-leased-executor"
		longWorkspace.UID = "long-leased-workspace-uid"
		longKube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(longWorkspace, actor).Build()

		admitted, err := workspacesmodel.AcquireExecutorLease(
			context.Background(),
			longKube,
			longKube,
			longWorkspace,
			actor,
			now,
			now.Add(time.Hour),
			workspacesmodel.WithLeaseDuration(21*time.Minute),
		)
		require.NoError(t, err)
		require.True(t, admitted)
		require.NoError(t, longKube.Get(context.Background(), client.ObjectKeyFromObject(longWorkspace), longWorkspace))

		later := now.Add(10 * time.Second)
		renewAt, held := workspacesmodel.ExecutorLeaseRenewAt(longWorkspace, actor.UID, later)
		require.True(t, held)
		assert.True(t, later.Equal(renewAt), "long lease must be due immediately at %s, got %s", later, renewAt)
	})
}
