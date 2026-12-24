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

package workspace

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/objects/repositories/volumeaccess"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/internal/testutil/workspacetest"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
)

// laggingWorktrees is a manager client whose Worktree reads come from a
// separate cache client the test advances by hand, while every write and
// every other read reach the API server.
type laggingWorktrees struct {
	server client.WithWatch
	cache  client.WithWatch
	client client.WithWatch
}

func newLaggingWorktrees(t *testing.T, server client.WithWatch, cached ...client.Object) *laggingWorktrees {
	t.Helper()

	cache := fake.NewClientBuilder().
		WithScheme(workspacetest.NewScheme(t)).
		WithObjects(cached...).
		WithIndex(new(repositoriesv1alpha1.Worktree), WorktreeHolderIndex, WorktreeHolderIndexValues).
		Build()

	lagging := &laggingWorktrees{server: server, cache: cache}
	lagging.client = interceptor.NewClient(server, interceptor.Funcs{
		Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if _, ok := obj.(*repositoriesv1alpha1.Worktree); ok {
				return cache.Get(ctx, key, obj, opts...)
			}

			return cl.Get(ctx, key, obj, opts...)
		},
		List: func(ctx context.Context, cl client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if _, ok := list.(*repositoriesv1alpha1.WorktreeList); ok {
				return cache.List(ctx, list, opts...)
			}

			return cl.List(ctx, list, opts...)
		},
	})

	return lagging
}

// catchUp copies the server's Worktree into the cache, as an informer does
// when the watch event arrives.
func (l *laggingWorktrees) catchUp(t *testing.T, key client.ObjectKey) {
	t.Helper()

	current := new(repositoriesv1alpha1.Worktree)
	require.NoError(t, l.server.Get(t.Context(), key, current))

	cached := new(repositoriesv1alpha1.Worktree)
	require.NoError(t, l.cache.Get(t.Context(), key, cached))

	current.ResourceVersion = cached.ResourceVersion
	require.NoError(t, l.cache.Update(t.Context(), current))
}

func heldWorktree(t *testing.T, name string, holders ...holdset.Holder) *repositoriesv1alpha1.Worktree {
	t.Helper()

	worktree := &repositoriesv1alpha1.Worktree{
		Name:      name,
		Namespace: testObjNamespace,
		UID:       types.UID(name + "-uid"),
	}
	require.NoError(t, worktreeobj.EncodeHolds(worktree, holdset.State{Holders: holders}))

	return worktree
}

func liveHolds(t *testing.T, server client.Client, worktree *repositoriesv1alpha1.Worktree, holder holdset.Holder) bool {
	t.Helper()

	current := new(repositoriesv1alpha1.Worktree)
	require.NoError(t, server.Get(t.Context(), client.ObjectKeyFromObject(worktree), current))

	return worktreeobj.Holds(current, holder)
}

// ROOT CAUSE:
//
// ReleaseOldWorktreeMounts found the holds to release in the informer cache
// and then stamped the Workspace generation on the runtime Pod. Every later
// pass at that generation returned early on the stamp. A hold the cache did
// not show yet (admitted by the pass just before a spec change removed the
// mount) was skipped in the stamping pass, and the pass its Worktree event
// started returned early too, so the Worktree stayed held until the
// Workspace was suspended or deleted.
//
// The release now acts on every pass, on the holds the cache shows. A
// candidate whose cached hold already matches the plan costs no read, so a
// steady-state pass stays cache-only without a checkpoint on the Pod.
func TestReleaseOldWorktreeMounts(t *testing.T) {
	t.Parallel()

	newWorkspace := func() *workspacesv1alpha1.Workspace {
		return &workspacesv1alpha1.Workspace{
			Name:       "mount-ws",
			Namespace:  testObjNamespace,
			UID:        types.UID("mount-ws-uid"),
			Generation: 2,
		}
	}
	newPod := func(ws *workspacesv1alpha1.Workspace) *corev1.Pod {
		return &corev1.Pod{
			Name:      ws.Name,
			Namespace: ws.Namespace,
			UID:       types.UID("runtime-uid"),
		}
	}

	t.Run("releases a hold the cache shows only after an earlier pass", func(t *testing.T) {
		t.Parallel()

		raw := newWorkspace()
		pod := newPod(raw)
		holder := worktreeobj.WorkspaceHolder(raw, worktreeobj.Read)
		removed := heldWorktree(t, "removed", holder)

		server := k8stest.NewFakeClient(t, raw, pod, removed)
		// The cache has not seen the admission yet.
		lagging := newLaggingWorktrees(t, server, heldWorktree(t, "removed"))

		ws := New(raw)
		ws.Plan = new(workspaceobj.ResolvedWorkspace)
		ws.Pod = pod

		require.NoError(t, ws.ReleaseOldWorktreeMounts(t.Context(), lagging.client, server))
		require.True(t, liveHolds(t, server, removed, holder), "a hold the cache does not show is released on a later pass")

		// The Worktree event arrives and starts the next pass.
		lagging.catchUp(t, client.ObjectKeyFromObject(removed))

		current := new(corev1.Pod)
		require.NoError(t, server.Get(t.Context(), client.ObjectKeyFromObject(pod), current))
		ws.Pod = current

		require.NoError(t, ws.ReleaseOldWorktreeMounts(t.Context(), lagging.client, server))
		assert.False(t, liveHolds(t, server, removed, holder), "the pass the Worktree event starts must release the hold")
	})

	t.Run("reads nothing live and writes nothing when the cached holds match the plan", func(t *testing.T) {
		t.Parallel()

		raw := newWorkspace()
		pod := newPod(raw)
		kept := heldWorktree(t, "kept", worktreeobj.WorkspaceHolder(raw, worktreeobj.Read))

		counter := k8stest.NewCallCounter()
		server := counter.Wrap(k8stest.NewFakeClient(t, raw, pod, kept))
		lagging := newLaggingWorktrees(t, server, kept.DeepCopy())

		ws := New(raw)
		ws.Plan = &workspaceobj.ResolvedWorkspace{WorktreeMounts: []*repositoriesv1alpha1.Worktree{kept}}
		ws.Pod = pod

		require.NoError(t, ws.ReleaseOldWorktreeMounts(t.Context(), lagging.client, server))

		calls := counter.Snapshot()
		assert.Zero(t, calls.Reads(), "a cached hold that matches the plan needs no live read")
		assert.Zero(t, calls.ObjectWrites(), "a steady-state pass writes nothing")
	})
}

func heldRepositoryLease(t *testing.T, repository *repositoriesv1alpha1.Repository, holders ...holdset.Holder) *coordinationv1.Lease {
	t.Helper()

	store := volumeaccess.Gate{}.Store(repository)
	lease := &coordinationv1.Lease{
		Name:            store.Key.Name,
		Namespace:       store.Key.Namespace,
		Labels:          store.Labels,
		OwnerReferences: store.OwnerReferences,
	}
	require.NoError(t, holdset.Encode(lease, volumeaccess.StateAnnotation, holdset.State{Holders: holders}))

	return lease
}

func TestReleaseRepositoryMounts(t *testing.T) {
	t.Parallel()

	t.Run("releases the holds the cache index shows without listing Repositories", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{Name: "repo-ws", Namespace: testObjNamespace, UID: "repo-ws-uid"}
		other := &workspacesv1alpha1.Workspace{Name: "other-ws", Namespace: testObjNamespace, UID: "other-ws-uid"}
		mounted := &repositoriesv1alpha1.Repository{Name: "mounted", Namespace: testObjNamespace, UID: "mounted-uid"}
		unrelated := &repositoriesv1alpha1.Repository{Name: "unrelated", Namespace: testObjNamespace, UID: "unrelated-uid"}

		holder := volumeaccess.Holder(volumeaccess.KindWorkspace, ws, volumeaccess.Mount)
		otherHolder := volumeaccess.Holder(volumeaccess.KindWorkspace, other, volumeaccess.Mount)
		mountedLease := heldRepositoryLease(t, mounted, holder, otherHolder)
		unrelatedLease := heldRepositoryLease(t, unrelated, otherHolder)

		objects := []client.Object{ws, other, mounted, unrelated, mountedLease, unrelatedLease}
		cache := fake.NewClientBuilder().
			WithScheme(workspacetest.NewScheme(t)).
			WithObjects(objects...).
			WithIndex(new(repositoriesv1alpha1.Worktree), WorktreeHolderIndex, WorktreeHolderIndexValues).
			WithIndex(new(coordinationv1.Lease), RepositoryHolderIndex, RepositoryHolderIndexValues).
			Build()
		counter := k8stest.NewCallCounter()
		live := counter.Wrap(cache)

		require.NoError(t, ReleaseRepositoryMounts(t.Context(), cache, live, ws))

		assert.Zero(t, counter.Snapshot().Lists, "the release must not list Repositories or Leases live")
		assert.EqualValues(t, 1, counter.Snapshot().Gets, "only the Lease ws holds is read live")

		current := new(coordinationv1.Lease)
		require.NoError(t, cache.Get(t.Context(), client.ObjectKeyFromObject(mountedLease), current))
		assert.False(t, volumeaccess.Holds(current, holder.Key()), "ws's hold is released")
		assert.True(t, volumeaccess.Holds(current, otherHolder.Key()), "another Workspace keeps its hold")
	})
}
