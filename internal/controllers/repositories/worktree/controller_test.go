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

package worktreectrl

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	coordinationv1 "k8s.io/api/coordination/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/controllers/repositories/repotest"
	"github.com/nekomeowww/rc/internal/objects/repositories/volumeaccess"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
)

func TestCallBudget(t *testing.T) {
	t.Parallel()

	t.Run("a ready Worktree costs zero writes and zero uncached reads", func(t *testing.T) {
		t.Parallel()

		repository, source := phaseRepository(t)
		worktree, claim, job := readyWorktree(t)
		lease := &coordinationv1.Lease{Name: volumeaccess.LeaseKey(repository).Name, Namespace: phaseNamespace}
		base := repotest.FakeBuilder(t, repository, source, claim, job, lease, worktree).Build()

		cached, live := k8stest.NewCallCounter(), k8stest.NewCallCounter()
		r, err := New(repotest.SplitKube(cached.Wrap(base), live.Wrap(base)), repotest.RunnerImage)
		require.NoError(t, err)

		result := reconcileWorktree(t, r, worktree)
		assert.Zero(t, result)
		assert.Zero(t, cached.Snapshot().ObjectWrites())
		assert.Zero(t, cached.Snapshot().StatusWrites())
		assert.Zero(t, live.Snapshot().Reads(), "a ready Worktree reads only the cache")
	})

	t.Run("a deleting Worktree that waits for a mount costs zero writes and zero uncached reads", func(t *testing.T) {
		t.Parallel()

		repository, source := phaseRepository(t)
		worktree, claim, job := readyWorktree(t)
		worktree.DeletionTimestamp = new(metav1.Now())
		require.NoError(t, worktreeobj.EncodeHolds(worktree, holdset.State{Closed: true}))

		blocker := &workspacesv1alpha1.Workspace{
			Name: "mounting", Namespace: phaseNamespace, UID: "mounting-uid",
			Spec: workspacesv1alpha1.WorkspaceSpec{Mounts: []workspacesv1alpha1.WorkspaceMount{{Name: phaseWorktree, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: phaseWorktree}}}},
		}

		worktree.Status.Conditions = append(worktree.Status.Conditions, metav1.Condition{
			Type:               repositoriesv1alpha1.WorktreeConditionDeletionBlocked,
			Status:             metav1.ConditionTrue,
			ObservedGeneration: 1,
			Reason:             repositoriesv1alpha1.DeletionBlockedReasonWaitingForMounts,
			Message:            "Waiting for Workspaces that mount this Worktree: mounting",
			LastTransitionTime: metav1.Now(),
		})
		base := repotest.FakeBuilder(t, repository, source, claim, job, blocker, worktree).Build()

		cached, live := k8stest.NewCallCounter(), k8stest.NewCallCounter()
		r, err := New(repotest.SplitKube(cached.Wrap(base), live.Wrap(base)), repotest.RunnerImage)
		require.NoError(t, err)

		result := reconcileWorktree(t, r, worktree)
		assert.Zero(t, result, "the Workspace watch ends the wait")
		assert.Zero(t, cached.Snapshot().ObjectWrites())
		assert.Zero(t, cached.Snapshot().StatusWrites())
		assert.Zero(t, live.Snapshot().Reads())
	})
}

const (
	podWatchNamespace = "team"
	podWatchWorktree  = "clone"
)
