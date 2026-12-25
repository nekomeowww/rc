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

package worktreeexecctrl_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/internal/controllers/repositories/oneshot"
	"github.com/nekomeowww/rc/internal/controllers/repositories/repoindex"
	"github.com/nekomeowww/rc/internal/controllers/repositories/repotest"
	worktreeexecctrl "github.com/nekomeowww/rc/internal/controllers/repositories/worktreeexec"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
)

const (
	namespace    = "default"
	execName     = "feature-exec"
	worktreeName = "feature"
)

func readyWorktree(holders ...holdset.Holder) *repositoriesv1alpha1.Worktree {
	worktree := &repositoriesv1alpha1.Worktree{
		Name: worktreeName, Namespace: namespace, UID: "worktree-uid", Generation: 1,
		Status: repositoriesv1alpha1.WorktreeStatus{
			ObservedGeneration: 1,
			VolumeClaimName:    "feature-pvc",
			Conditions: []metav1.Condition{{
				Type: repositoriesv1alpha1.WorktreeConditionReady, Status: metav1.ConditionTrue, ObservedGeneration: 1, Reason: "WorktreeReady",
			}},
		},
	}
	if len(holders) > 0 {
		err := holdset.Encode(worktree, worktreeobj.HoldersAnnotation, holdset.State{Holders: holders})
		if err != nil {
			panic(err)
		}
	}

	return worktree
}

func workspaceWriter() holdset.Holder {
	return holdset.Holder{Kind: worktreeobj.KindWorkspace, Name: "developer", UID: "workspace-uid", Mode: worktreeobj.Write}
}

// newExec returns an exec that has not been accepted yet.
func newExec() *repositoriesv1alpha1.WorktreeExec {
	return &repositoriesv1alpha1.WorktreeExec{
		Name: execName, Namespace: namespace, UID: "exec-uid", Generation: 1,
		Spec: repositoriesv1alpha1.WorktreeExecSpec{
			WorktreeRef: repositoriesv1alpha1.WorktreeReference{Name: worktreeName},
			Command:     []string{"true"},
		},
	}
}

// acceptedExec returns an exec that recorded its Job.
func acceptedExec() *repositoriesv1alpha1.WorktreeExec {
	exec := newExec()
	exec.Status = repositoriesv1alpha1.WorktreeExecStatus{JobName: execName, Conditions: []metav1.Condition{{
		Type: repositoriesv1alpha1.WorktreeExecConditionSucceeded, Status: metav1.ConditionUnknown, ObservedGeneration: 1, Reason: "JobCreated",
		LastTransitionTime: metav1.Now(),
	}}}

	return exec
}

func ownedJob(exec *repositoriesv1alpha1.WorktreeExec, status batchv1.JobStatus) *batchv1.Job {
	return &batchv1.Job{
		Name: exec.Name, Namespace: exec.Namespace,
		OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(exec, repositoriesv1alpha1.GroupVersion.WithKind("WorktreeExec"))},
		Status:          status,
	}
}

func newReconciler(t *testing.T, c client.Client) *worktreeexecctrl.Reconciler {
	t.Helper()

	r, err := worktreeexecctrl.New(repotest.Kube(c), repotest.RunnerImage)
	require.NoError(t, err)

	return r
}

func reconcileOnce(t *testing.T, r *worktreeexecctrl.Reconciler, obj client.Object) (reconcile.Result, error) {
	t.Helper()

	return r.Reconcile(t.Context(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(obj)})
}

func succeeded(t *testing.T, c client.Client) *metav1.Condition {
	t.Helper()

	current := new(repositoriesv1alpha1.WorktreeExec)
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: namespace, Name: execName}, current))

	condition := meta.FindStatusCondition(current.Status.Conditions, repositoriesv1alpha1.WorktreeExecConditionSucceeded)
	require.NotNil(t, condition)

	return condition
}

func holders(t *testing.T, c client.Client) []holdset.Holder {
	t.Helper()

	current := new(repositoriesv1alpha1.Worktree)
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: namespace, Name: worktreeName}, current))

	state, err := worktreeobj.Decode(current)
	require.NoError(t, err)

	return state.Holders
}

func TestReconciler(t *testing.T) {
	t.Parallel()

	t.Run("waits without a requeue while a Workspace holds the Worktree for writing", func(t *testing.T) {
		t.Parallel()

		c := repotest.FakeBuilder(t, readyWorktree(workspaceWriter()), newExec()).Build()
		r := newReconciler(t, c)

		result, err := reconcileOnce(t, r, newExec())
		require.NoError(t, err)
		assert.Zero(t, result, "the Worktree watch wakes the exec")
		assert.Equal(t, "WaitingForWorktree", succeeded(t, c).Reason)
		assert.True(t, apierrors.IsNotFound(c.Get(t.Context(), client.ObjectKey{Namespace: namespace, Name: execName}, new(batchv1.Job))))
	})

	t.Run("fails an exec whose Worktree does not exist", func(t *testing.T) {
		t.Parallel()

		c := repotest.FakeBuilder(t, newExec()).Build()
		_, err := reconcileOnce(t, newReconciler(t, c), newExec())
		require.NoError(t, err)

		condition := succeeded(t, c)
		assert.Equal(t, metav1.ConditionFalse, condition.Status)
		assert.Equal(t, "WorktreeUnavailable", condition.Reason)
	})

	t.Run("marks a recorded missing Job lost instead of running the command again", func(t *testing.T) {
		t.Parallel()

		c := repotest.FakeBuilder(t, readyWorktree(), acceptedExec()).Build()
		_, err := reconcileOnce(t, newReconciler(t, c), acceptedExec())
		require.NoError(t, err)

		assert.True(t, apierrors.IsNotFound(c.Get(t.Context(), client.ObjectKey{Namespace: namespace, Name: execName}, new(batchv1.Job))))
		condition := succeeded(t, c)
		assert.Equal(t, metav1.ConditionFalse, condition.Status)
		assert.Equal(t, "JobLost", condition.Reason)
	})

	t.Run("restores a missing writer holder while a Job is running", func(t *testing.T) {
		t.Parallel()

		exec := acceptedExec()
		c := repotest.FakeBuilder(t, readyWorktree(), exec, ownedJob(exec, batchv1.JobStatus{})).Build()
		_, err := reconcileOnce(t, newReconciler(t, c), exec)
		require.NoError(t, err)

		got := holders(t, c)
		require.Len(t, got, 1)
		assert.Equal(t, exec.UID, got[0].UID)
		assert.Equal(t, worktreeobj.Write, got[0].Mode)
	})

	t.Run("stops a running Job when another writer holds its Worktree", func(t *testing.T) {
		t.Parallel()

		exec := acceptedExec()
		c := repotest.FakeBuilder(t, readyWorktree(workspaceWriter()), exec, ownedJob(exec, batchv1.JobStatus{})).Build()
		r := newReconciler(t, c)

		_, err := reconcileOnce(t, r, exec)
		require.NoError(t, err)
		assert.True(t, apierrors.IsNotFound(c.Get(t.Context(), client.ObjectKey{Namespace: namespace, Name: execName}, new(batchv1.Job))))
		condition := succeeded(t, c)
		assert.Equal(t, metav1.ConditionUnknown, condition.Status)
		assert.Equal(t, "StoppingAfterWriterLost", condition.Reason)

		_, err = reconcileOnce(t, r, exec)
		require.NoError(t, err)
		condition = succeeded(t, c)
		assert.Equal(t, metav1.ConditionFalse, condition.Status)
		assert.Equal(t, "WriterLost", condition.Reason)
	})

	t.Run("keeps its holder until Pods from a lost Job are gone", func(t *testing.T) {
		t.Parallel()

		exec := acceptedExec()
		pod := &corev1.Pod{Name: "orphaned-command-pod", Namespace: namespace, Labels: map[string]string{
			batchv1.JobNameLabel:         exec.Status.JobName,
			repoobj.WorktreeExecUIDLabel: string(exec.UID),
		}}
		c := repotest.FakeBuilder(t, readyWorktree(repoobj.ExecHolder(exec)), exec, pod).Build()
		r := newReconciler(t, c)

		mapped := repoindex.ForJobPod(c, func() client.ObjectList { return new(repositoriesv1alpha1.WorktreeExecList) })(t.Context(), pod)
		assert.Equal(t, []reconcile.Request{{NamespacedName: client.ObjectKeyFromObject(exec)}}, mapped)

		_, err := reconcileOnce(t, r, exec)
		require.NoError(t, err)
		assert.Len(t, holders(t, c), 1)
		condition := succeeded(t, c)
		assert.Equal(t, metav1.ConditionUnknown, condition.Status)
		assert.Equal(t, "StoppingAfterJobLost", condition.Reason)

		_, err = reconcileOnce(t, r, exec)
		require.NoError(t, err)
		assert.Empty(t, holders(t, c))
		condition = succeeded(t, c)
		assert.Equal(t, metav1.ConditionFalse, condition.Status)
		assert.Equal(t, "JobLost", condition.Reason)
	})

	// ROOT CAUSE:
	//
	// finishLost stopped the Pods of a lost Job by the Job name label alone.
	// A Pod of another Job with the same name, or any Pod carrying that
	// label, was deleted as if it ran this exec's command, and it also kept
	// the exec waiting.
	//
	// The exec Job's Pods now carry the exec UID, and only Pods with that
	// UID are stopped and waited for.
	t.Run("does not stop a Pod of another Job with the lost Job's name", func(t *testing.T) {
		t.Parallel()

		exec := acceptedExec()
		other := &corev1.Pod{
			Name: "other-command-pod", Namespace: namespace,
			Labels: map[string]string{
				batchv1.JobNameLabel:       exec.Status.JobName,
				batchv1.ControllerUidLabel: "other-job-uid",
			},
		}
		c := repotest.FakeBuilder(t, readyWorktree(repoobj.ExecHolder(exec)), exec, other).Build()

		_, err := reconcileOnce(t, newReconciler(t, c), exec)
		require.NoError(t, err)
		require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(other), new(corev1.Pod)), "a Pod of another Job must not be stopped")
		assert.Empty(t, holders(t, c))
		assert.Equal(t, "JobLost", succeeded(t, c).Reason)
	})

	t.Run("releases its writer holder after the Job finishes", func(t *testing.T) {
		t.Parallel()

		exec := acceptedExec()
		job := ownedJob(exec, batchv1.JobStatus{Conditions: []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}}})
		c := repotest.FakeBuilder(t, readyWorktree(repoobj.ExecHolder(exec)), exec, job).Build()

		_, err := reconcileOnce(t, newReconciler(t, c), exec)
		require.NoError(t, err)
		assert.Empty(t, holders(t, c))
		assert.Equal(t, metav1.ConditionTrue, succeeded(t, c).Status)
	})

	t.Run("maps a Worktree change to the execs that reference it", func(t *testing.T) {
		t.Parallel()

		c := repotest.FakeBuilder(t, readyWorktree(), newExec()).Build()
		got := repoindex.WorktreeExecs.Requests(t.Context(), c, namespace, worktreeName)
		assert.Equal(t, []reconcile.Request{{Namespace: namespace, Name: execName}}, got)
	})

	// ROOT CAUSE:
	//
	// WorktreeExec objects applied directly without rcctl lacked an
	// OwnerReference to their parent Worktree. Deleting the Worktree left the
	// exec and its Job/Pods behind, which could strand the child PVC in
	// Terminating under kubernetes.io/pvc-protection.
	//
	// Starting an exec now patches a non-controller OwnerReference to the
	// parent Worktree when absent and avoids redundant patches on later passes.
	t.Run("attaches a non-controller OwnerReference to the parent Worktree once", func(t *testing.T) {
		t.Parallel()

		writer := workspaceWriter()
		worktree := readyWorktree(writer)
		patches := 0
		c := repotest.FakeBuilder(t, worktree, newExec()).
			WithInterceptorFuncs(interceptor.Funcs{
				Patch: func(ctx context.Context, kube client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
					if _, ok := obj.(*repositoriesv1alpha1.WorktreeExec); ok {
						patches++
					}

					return kube.Patch(ctx, obj, patch, opts...)
				},
			}).
			Build()
		r := newReconciler(t, c)

		_, err := reconcileOnce(t, r, newExec())
		require.NoError(t, err)
		assert.Equal(t, 1, patches)

		persisted := new(repositoriesv1alpha1.WorktreeExec)
		require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: namespace, Name: execName}, persisted))
		require.Len(t, persisted.OwnerReferences, 1)
		owner := persisted.OwnerReferences[0]
		assert.Equal(t, "Worktree", owner.Kind)
		assert.Equal(t, worktree.UID, owner.UID)
		assert.Nil(t, owner.Controller)
		assert.Nil(t, owner.BlockOwnerDeletion)

		_, err = reconcileOnce(t, r, newExec())
		require.NoError(t, err)
		assert.Equal(t, 1, patches)

		require.NoError(t, (worktreeobj.MountAccess{Client: c, Reader: c}).Release(t.Context(), client.ObjectKeyFromObject(worktree), worktree.UID, writer.Key()))

		_, err = reconcileOnce(t, r, newExec())
		require.NoError(t, err)
		assert.Equal(t, 1, patches)

		job := new(batchv1.Job)
		require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: namespace, Name: execName}, job))
		require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: namespace, Name: execName}, persisted))
		assert.True(t, metav1.IsControlledBy(job, persisted))
	})
}

func TestWriteAhead(t *testing.T) {
	t.Parallel()

	t.Run("records the execution before an ambiguous Job creation failure", func(t *testing.T) {
		t.Parallel()

		createErr := errors.New("injected ambiguous Job creation error")
		c := repotest.FakeBuilder(t, readyWorktree(), newExec()).
			WithInterceptorFuncs(interceptor.Funcs{
				Create: func(ctx context.Context, kube client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
					if _, ok := obj.(*batchv1.Job); ok {
						return createErr
					}

					return kube.Create(ctx, obj, opts...)
				},
			}).
			Build()
		r := newReconciler(t, c)

		_, err := reconcileOnce(t, r, newExec())
		require.ErrorIs(t, err, createErr)
		assert.Equal(t, "JobScheduled", succeeded(t, c).Reason)
		assert.Len(t, holders(t, c), 1, "the holder stays while Job creation is ambiguous")

		_, err = reconcileOnce(t, r, newExec())
		require.NoError(t, err)
		assert.Empty(t, holders(t, c))
		assert.Equal(t, "JobLost", succeeded(t, c).Reason)
	})
}

func TestCompletedAt(t *testing.T) {
	t.Parallel()

	at := func(minute int) metav1.Time {
		return metav1.NewTime(time.Date(2026, time.March, 1, 12, minute, 0, 0, time.UTC))
	}

	for _, tc := range []struct {
		name   string
		status batchv1.JobStatus
		want   metav1.Time
	}{
		{
			name: "a succeeded Job records its completion time",
			status: batchv1.JobStatus{CompletionTime: new(at(5)), Conditions: []batchv1.JobCondition{
				{Type: batchv1.JobComplete, Status: corev1.ConditionTrue, LastTransitionTime: at(6)},
			}},
			want: at(5),
		},
		{
			name: "a failed Job records its failure transition time",
			status: batchv1.JobStatus{Conditions: []batchv1.JobCondition{
				{Type: batchv1.JobFailed, Status: corev1.ConditionTrue, LastTransitionTime: at(7)},
			}},
			want: at(7),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			exec := acceptedExec()
			c := repotest.FakeBuilder(t, exec, ownedJob(exec, tc.status)).Build()
			r := newReconciler(t, c)

			for range 2 {
				_, err := reconcileOnce(t, r, exec)
				require.NoError(t, err)

				current := new(repositoriesv1alpha1.WorktreeExec)
				require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(exec), current))
				require.NotNil(t, current.Status.CompletedAt)
				assert.True(t, current.Status.CompletedAt.Equal(&tc.want), "a later pass never moves the completion time")
				assert.NotEqual(t, metav1.ConditionUnknown, succeeded(t, c).Status)
			}
		})
	}

	t.Run("a lost Job records the time the failure was written", func(t *testing.T) {
		t.Parallel()

		before := metav1.NewTime(time.Now().Add(-time.Second))
		c := repotest.FakeBuilder(t, acceptedExec()).Build()
		_, err := reconcileOnce(t, newReconciler(t, c), acceptedExec())
		require.NoError(t, err)

		current := new(repositoriesv1alpha1.WorktreeExec)
		require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(acceptedExec()), current))
		require.NotNil(t, current.Status.CompletedAt)
		assert.False(t, current.Status.CompletedAt.Before(&before))
	})

	t.Run("backfills a result recorded before the field existed", func(t *testing.T) {
		t.Parallel()

		exec := acceptedExec()
		exec.Status.Conditions[0] = metav1.Condition{Type: repositoriesv1alpha1.WorktreeExecConditionSucceeded, Status: metav1.ConditionTrue, Reason: "CommandSucceeded", LastTransitionTime: at(9)}
		c := repotest.FakeBuilder(t, exec).Build()
		r := newReconciler(t, c)

		for range 2 {
			_, err := reconcileOnce(t, r, exec)
			require.NoError(t, err)

			current := new(repositoriesv1alpha1.WorktreeExec)
			require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(exec), current))
			require.NotNil(t, current.Status.CompletedAt)

			want := at(9)
			assert.True(t, current.Status.CompletedAt.Equal(&want))
		}
	})
}

func TestCallBudget(t *testing.T) {
	t.Parallel()

	t.Run("a finished exec costs zero writes and zero uncached reads", func(t *testing.T) {
		t.Parallel()

		completed := metav1.NewTime(time.Now().Add(-time.Minute))
		exec := acceptedExec()
		exec.Status.CompletedAt = &completed
		exec.Status.Conditions = []metav1.Condition{
			{Type: repositoriesv1alpha1.WorktreeExecConditionSucceeded, Status: metav1.ConditionTrue, Reason: "CommandSucceeded", ObservedGeneration: 1, LastTransitionTime: completed},
			{Type: "Ready", Status: metav1.ConditionTrue, Reason: "Succeeded", ObservedGeneration: 1, LastTransitionTime: completed},
		}
		base := repotest.FakeBuilder(t, readyWorktree(), exec).Build()

		cached, live := k8stest.NewCallCounter(), k8stest.NewCallCounter()
		r, err := worktreeexecctrl.New(repotest.SplitKube(cached.Wrap(base), live.Wrap(base)), repotest.RunnerImage)
		require.NoError(t, err)

		result, err := reconcileOnce(t, r, exec)
		require.NoError(t, err)
		assert.Zero(t, result)
		assert.Zero(t, cached.Snapshot().ObjectWrites())
		assert.Zero(t, cached.Snapshot().StatusWrites())
		assert.Zero(t, live.Snapshot().Reads(), "a finished exec reads only the cache")
	})

	t.Run("a running exec that holds its writer costs zero writes and zero uncached reads", func(t *testing.T) {
		t.Parallel()

		exec := acceptedExec()
		exec.Status.Conditions = []metav1.Condition{
			{Type: repositoriesv1alpha1.WorktreeExecConditionSucceeded, Status: metav1.ConditionUnknown, Reason: "CommandRunning", Message: "Command has not completed", ObservedGeneration: 1, LastTransitionTime: metav1.Now()},
			{Type: "Ready", Status: metav1.ConditionUnknown, Reason: "CommandRunning", Message: "Command has not completed", ObservedGeneration: 1, LastTransitionTime: metav1.Now()},
		}
		base := repotest.FakeBuilder(t, readyWorktree(repoobj.ExecHolder(exec)), exec, ownedJob(exec, batchv1.JobStatus{})).Build()

		cached, live := k8stest.NewCallCounter(), k8stest.NewCallCounter()
		r, err := worktreeexecctrl.New(repotest.SplitKube(cached.Wrap(base), live.Wrap(base)), repotest.RunnerImage)
		require.NoError(t, err)

		result, err := reconcileOnce(t, r, exec)
		require.NoError(t, err)
		assert.Zero(t, result)
		assert.Zero(t, cached.Snapshot().ObjectWrites())
		assert.Zero(t, cached.Snapshot().StatusWrites())
		assert.Zero(t, live.Snapshot().Reads(), "a running exec reads only the cache")
	})
}

func TestWorktreeExecReasonJobLost(t *testing.T) {
	t.Parallel()

	t.Run("matches the oneshot JobLost reason", func(t *testing.T) {
		t.Parallel()

		// A stopping exec and an exec whose Job vanished without stopping
		// must fail with the same reason.
		assert.Equal(t, oneshot.ReasonJobLost, string(repositoriesv1alpha1.WorktreeExecReasonJobLost))
	})
}
