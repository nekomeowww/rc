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

package workspaceexecs_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
)

func TestWorkspaceExecs(t *testing.T) {
	t.Parallel()

	const (
		testNamespace = "default"
		targetName    = "shared"
	)

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	ws := &workspacesv1alpha1.Workspace{Name: targetName, Namespace: testNamespace}
	pod := &corev1.Pod{Name: targetName, Namespace: testNamespace, UID: "pod-uid-1"}

	wsActive := &workspacesv1alpha1.WorkspaceExec{
		Name:      "exec-active",
		Namespace: testNamespace,
		Spec: workspacesv1alpha1.WorkspaceExecSpec{
			TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
				Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
				Name: targetName,
			},
		},
		Status: workspacesv1alpha1.WorkspaceExecStatus{
			Phase:          workspacesv1alpha1.WorkspaceExecPhaseRunning,
			RuntimePodName: pod.Name,
			RuntimePodUID:  string(pod.UID),
		},
	}
	wsDone := &workspacesv1alpha1.WorkspaceExec{
		Name:      "exec-done",
		Namespace: testNamespace,
		Spec: workspacesv1alpha1.WorkspaceExecSpec{
			TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
				Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
				Name: targetName,
			},
		},
		Status: workspacesv1alpha1.WorkspaceExecStatus{
			Phase:          workspacesv1alpha1.WorkspaceExecPhaseSucceeded,
			RuntimePodName: pod.Name,
			RuntimePodUID:  string(pod.UID),
		},
	}
	envExec := &workspacesv1alpha1.WorkspaceExec{
		Name:      "exec-env",
		Namespace: testNamespace,
		Spec: workspacesv1alpha1.WorkspaceExecSpec{
			TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
				Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment,
				Name: targetName,
			},
		},
		Status: workspacesv1alpha1.WorkspaceExecStatus{
			Phase: workspacesv1alpha1.WorkspaceExecPhasePending,
		},
	}

	kubeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, func(obj client.Object) []string {
			exec := obj.(*workspacesv1alpha1.WorkspaceExec)
			if exec.Spec.TargetRef.Name == "" {
				return nil
			}

			return []string{exec.Spec.TargetRef.Name}
		}).
		WithObjects(wsActive, wsDone, envExec).
		Build()

	wsItems, err := workspaceexecs.FindManyInWorkspace(t.Context(), kubeClient, ws)
	require.NoError(t, err)
	require.Len(t, wsItems, 2)
	assert.True(t, workspaceexecs.HasActive(wsItems))
	assert.True(t, workspaceexecs.HasActiveOnPod(wsItems, pod))
	assert.False(t, workspaceexecs.HasActiveOnPod(wsItems, &corev1.Pod{Name: pod.Name, UID: "other-uid"}))

	liveItems, err := workspaceexecs.FindManyLiveInWorkspace(t.Context(), kubeClient, ws)
	require.NoError(t, err)
	require.Len(t, liveItems, 2)

	envItems, err := workspaceexecs.FindManyInEnvironment(t.Context(), kubeClient, testNamespace, targetName)
	require.NoError(t, err)
	require.Len(t, envItems, 1)
	assert.Equal(t, envExec.Name, envItems[0].Name)
	assert.True(t, workspaceexecs.HasActive(envItems))
}

func TestIndexExtractors(t *testing.T) {
	t.Parallel()

	const testWorkspaceName = "ws-1"

	assert.Equal(t, "status.runtimePodName", workspaceexecs.PodIndex)

	exec := &workspacesv1alpha1.WorkspaceExec{
		Namespace: "team-a",
		Name:      "exec-1",
		Spec: workspacesv1alpha1.WorkspaceExecSpec{
			TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
				Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
				Name: testWorkspaceName,
			},
		},
		Status: workspacesv1alpha1.WorkspaceExecStatus{
			RuntimePodName: "ws-1-pod",
		},
	}

	assert.Equal(t, []string{testWorkspaceName}, workspaceexecs.ExtractTargetNames(exec))
	assert.Equal(t, []string{"ws-1-pod"}, workspaceexecs.ExtractPodNames(exec))

	emptyExec := &workspacesv1alpha1.WorkspaceExec{}
	assert.Nil(t, workspaceexecs.ExtractTargetNames(emptyExec))
	assert.Nil(t, workspaceexecs.ExtractPodNames(emptyExec))
	assert.Nil(t, workspaceexecs.ExtractTargetNames(&corev1.Pod{}))
	assert.Nil(t, workspaceexecs.ExtractPodNames(&corev1.Pod{}))
}

func TestReadTarget(t *testing.T) {
	t.Parallel()

	const (
		testNamespace     = "default"
		testWorkspaceName = "ws-1"
	)

	scheme := runtime.NewScheme()
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	ws := &workspacesv1alpha1.Workspace{
		Name:      testWorkspaceName,
		Namespace: testNamespace,
		UID:       types.UID("ws-uid-1"),
	}
	env := &workspacesv1alpha1.WorkspaceEnvironment{
		Name:      "env-1",
		Namespace: testNamespace,
		UID:       types.UID("env-uid-1"),
	}

	liveClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws, env).Build()

	t.Run("returns Workspace when controller UID matches", func(t *testing.T) {
		t.Parallel()

		exec := &workspacesv1alpha1.WorkspaceExec{
			Namespace: testNamespace,
			Name:      "exec-ws",
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: workspacesv1alpha1.GroupVersion.String(),
					Kind:       string(workspacesv1alpha1.WorkspaceExecTargetWorkspace),
					Name:       ws.Name,
					UID:        ws.UID,
					Controller: new(true),
				},
			},
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
					Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
					Name: ws.Name,
				},
			},
		}

		target, err := workspaceexecs.ReadTarget(t.Context(), liveClient, exec)
		require.NoError(t, err)

		gotWS, ok := target.(*workspacesv1alpha1.Workspace)
		require.True(t, ok)
		assert.Equal(t, ws.UID, gotWS.UID)
	})

	t.Run("returns WorkspaceEnvironment when controller UID matches", func(t *testing.T) {
		t.Parallel()

		exec := &workspacesv1alpha1.WorkspaceExec{
			Namespace: testNamespace,
			Name:      "exec-env",
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: workspacesv1alpha1.GroupVersion.String(),
					Kind:       string(workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment),
					Name:       env.Name,
					UID:        env.UID,
					Controller: new(true),
				},
			},
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
					Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment,
					Name: env.Name,
				},
			},
		}

		target, err := workspaceexecs.ReadTarget(t.Context(), liveClient, exec)
		require.NoError(t, err)

		gotEnv, ok := target.(*workspacesv1alpha1.WorkspaceEnvironment)
		require.True(t, ok)
		assert.Equal(t, env.UID, gotEnv.UID)
	})

	t.Run("rejects replaced same-name target with mismatched UID or missing target", func(t *testing.T) {
		t.Parallel()

		mismatched := &workspacesv1alpha1.WorkspaceExec{
			Namespace: testNamespace,
			Name:      "exec-stale",
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: workspacesv1alpha1.GroupVersion.String(),
					Kind:       string(workspacesv1alpha1.WorkspaceExecTargetWorkspace),
					Name:       ws.Name,
					UID:        types.UID("old-ws-uid"),
					Controller: new(true),
				},
			},
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
					Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
					Name: ws.Name,
				},
			},
		}

		target, err := workspaceexecs.ReadTarget(t.Context(), liveClient, mismatched)
		require.NoError(t, err)
		assert.Nil(t, target)

		missing := mismatched.DeepCopy()
		missing.Spec.TargetRef.Name = "does-not-exist"
		target, err = workspaceexecs.ReadTarget(t.Context(), liveClient, missing)
		require.NoError(t, err)
		assert.Nil(t, target)

		unknownKind := mismatched.DeepCopy()
		unknownKind.Spec.TargetRef.Kind = "Unknown"
		target, err = workspaceexecs.ReadTarget(t.Context(), liveClient, unknownKind)
		require.NoError(t, err)
		assert.Nil(t, target)
	})

	t.Run("propagates live API errors", func(t *testing.T) {
		t.Parallel()

		boom := errors.New("live get failed")
		errReader := fake.NewClientBuilder().
			WithScheme(scheme).
			WithInterceptorFuncs(interceptor.Funcs{
				Get: func(_ context.Context, _ client.WithWatch, _ client.ObjectKey, _ client.Object, _ ...client.GetOption) error {
					return boom
				},
			}).
			Build()

		exec := &workspacesv1alpha1.WorkspaceExec{
			Namespace: testNamespace,
			Name:      "exec-err",
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
					Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
					Name: ws.Name,
				},
			},
		}

		target, err := workspaceexecs.ReadTarget(t.Context(), errReader, exec)
		assert.Nil(t, target)
		require.ErrorIs(t, err, boom)
	})
}

func TestSummarizeForWorkspace(t *testing.T) {
	t.Parallel()

	const testNamespace = "default"

	scheme := runtime.NewScheme()
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	t0 := metav1.NewTime(time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC))
	t1 := metav1.NewTime(time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC))
	t2 := metav1.NewTime(time.Date(2026, 12, 20, 11, 0, 0, 0, time.UTC))

	ws := &workspacesv1alpha1.Workspace{
		Name:      "ws-sum",
		Namespace: testNamespace,
		Status: workspacesv1alpha1.WorkspaceStatus{
			LastExecutionCompletedAt: &t0,
		},
	}

	cachedExec := &workspacesv1alpha1.WorkspaceExec{
		Name:      "exec-cached-done",
		Namespace: testNamespace,
		Spec: workspacesv1alpha1.WorkspaceExecSpec{
			TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
				Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
				Name: ws.Name,
			},
		},
		Status: workspacesv1alpha1.WorkspaceExecStatus{
			Phase:       workspacesv1alpha1.WorkspaceExecPhaseSucceeded,
			CompletedAt: &t1,
		},
	}

	liveActive := &workspacesv1alpha1.WorkspaceExec{
		Name:      "exec-live-active",
		Namespace: testNamespace,
		Spec: workspacesv1alpha1.WorkspaceExecSpec{
			TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
				Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
				Name: ws.Name,
			},
		},
		Status: workspacesv1alpha1.WorkspaceExecStatus{
			Phase: workspacesv1alpha1.WorkspaceExecPhaseRunning,
		},
	}

	liveNewerDone := &workspacesv1alpha1.WorkspaceExec{
		Name:      "exec-live-done",
		Namespace: testNamespace,
		Spec: workspacesv1alpha1.WorkspaceExecSpec{
			TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
				Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
				Name: ws.Name,
			},
		},
		Status: workspacesv1alpha1.WorkspaceExecStatus{
			Phase:       workspacesv1alpha1.WorkspaceExecPhaseFailed,
			CompletedAt: &t2,
		},
	}

	cachedClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
		WithObjects(cachedExec).
		Build()

	liveClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
		WithObjects(cachedExec, liveActive, liveNewerDone).
		Build()

	// Cached summary reads only cachedClient (0 active, t1 completion).
	cachedSummary, err := workspaceexecs.SummarizeForWorkspace(t.Context(), cachedClient, ws)
	require.NoError(t, err)
	assert.Equal(t, 0, cachedSummary.Active)
	assert.True(t, cachedSummary.Any)
	require.NotNil(t, cachedSummary.LastCompletion)
	assert.True(t, cachedSummary.LastCompletion.Equal(&t1))

	// Live summary reads liveClient (1 active, t2 completion).
	liveSummary, err := workspaceexecs.SummarizeLiveForWorkspace(t.Context(), liveClient, ws)
	require.NoError(t, err)
	assert.Equal(t, 1, liveSummary.Active)
	assert.True(t, liveSummary.Any)
	require.NotNil(t, liveSummary.LastCompletion)
	assert.True(t, liveSummary.LastCompletion.Equal(&t2))

	// Empty list still respects Workspace.Status.LastExecutionCompletedAt.
	emptyWS := &workspacesv1alpha1.Workspace{
		Name:      "ws-history-only",
		Namespace: testNamespace,
		Status: workspacesv1alpha1.WorkspaceStatus{
			LastExecutionCompletedAt: &t0,
		},
	}

	historySummary, err := workspaceexecs.SummarizeForWorkspace(t.Context(), cachedClient, emptyWS)
	require.NoError(t, err)
	assert.Equal(t, 0, historySummary.Active)
	assert.True(t, historySummary.Any)
	require.NotNil(t, historySummary.LastCompletion)
	assert.True(t, historySummary.LastCompletion.Equal(&t0))
}

func TestIdleClock(t *testing.T) {
	t.Parallel()

	earlier := metav1.NewTime(time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC))
	later := metav1.NewTime(earlier.Add(time.Hour))
	completedAt := func(at metav1.Time) workspacesv1alpha1.WorkspaceExec {
		return workspacesv1alpha1.WorkspaceExec{Status: workspacesv1alpha1.WorkspaceExecStatus{CompletedAt: &at}}
	}

	t.Run("never moves the recorded clock back", func(t *testing.T) {
		t.Parallel()

		older := metav1.NewTime(earlier.Add(-time.Minute))
		assert.True(t, workspaceexecs.LatestCompletion(&earlier, []workspacesv1alpha1.WorkspaceExec{completedAt(older)}).Equal(&earlier))
		assert.True(t, workspaceexecs.LatestCompletion(&earlier, []workspacesv1alpha1.WorkspaceExec{completedAt(later), {}}).Equal(&later))
		assert.Nil(t, workspaceexecs.LatestCompletion(nil, nil))
	})

	t.Run("compares a completion at the precision status stores", func(t *testing.T) {
		t.Parallel()

		inMemory := metav1.NewTime(earlier.Add(300 * time.Millisecond))
		assert.True(t, workspaceexecs.CompletionRecorded(&earlier, &inMemory))
		assert.False(t, workspaceexecs.CompletionRecorded(&earlier, &later))
		assert.False(t, workspaceexecs.CompletionRecorded(nil, &earlier))
		assert.True(t, workspaceexecs.CompletionRecorded(nil, nil), "an execution that never completed needs no record")
	})
}
