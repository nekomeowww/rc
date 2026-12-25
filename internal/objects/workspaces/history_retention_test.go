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
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	clocktesting "k8s.io/utils/clock/testing"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	processwire "github.com/nekomeowww/rc/internal/common/process"
)

type failingHistoryPruner struct {
	calls atomic.Int32
	err   error
}

func (pruner *failingHistoryPruner) PruneHistory(context.Context, processwire.Target, processwire.HistoryPolicy) error {
	pruner.calls.Add(1)
	return pruner.err
}

// blockingHistoryPruner is a Supervisor that never answers: PruneHistory
// returns only when its context ends.
type blockingHistoryPruner struct{}

func (blockingHistoryPruner) PruneHistory(ctx context.Context, _ processwire.Target, _ processwire.HistoryPolicy) error {
	<-ctx.Done()

	return ctx.Err()
}

// errorCountingSink is a logr.LogSink that counts Error calls.
type errorCountingSink struct {
	errors *atomic.Int32
}

func (errorCountingSink) Init(logr.RuntimeInfo)               {}
func (errorCountingSink) Enabled(int) bool                    { return true }
func (errorCountingSink) Info(int, string, ...any)            {}
func (sink errorCountingSink) Error(error, string, ...any)    { sink.errors.Add(1) }
func (sink errorCountingSink) WithValues(...any) logr.LogSink { return sink }
func (sink errorCountingSink) WithName(string) logr.LogSink   { return sink }

// historyWorkspace returns the Workspace whose runtime historyRuntimePod is.
func historyWorkspace() *workspacesv1alpha1.Workspace {
	return &workspacesv1alpha1.Workspace{Name: "ws", Namespace: "team-a", UID: "ws-uid"}
}

// historyRuntimePod returns a running runtime Pod with one container.
func historyRuntimePod(container string) *corev1.Pod {
	return &corev1.Pod{
		Name:      "ws",
		Namespace: "team-a",
		UID:       "pod-uid",
		Spec:      corev1.PodSpec{Containers: []corev1.Container{{Name: container}}},
		Status:    corev1.PodStatus{Phase: corev1.PodRunning},
	}
}

func TestHistoryRetentionUnreachableSupervisor(t *testing.T) {
	t.Parallel()

	workspace := historyWorkspace()
	runtimePod := historyRuntimePod
	newRetention := func(t *testing.T, pod *corev1.Pod, pruner HistoryPruner) *HistoryRetention {
		t.Helper()

		reader := fake.NewClientBuilder().WithObjects(pod).Build()

		return NewHistoryRetention(reader, pruner, clocktesting.NewFakeClock(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)))
	}

	// ROOT CAUSE:
	//
	// HistoryRetention.Sync sent the prune command to the rc-kube container
	// of every running runtime Pod. A Pod without that container, such as one
	// an older manager created, failed with "container not found" and each
	// failure was logged as an error.
	//
	// Sync now skips such a Pod without an exec and tries again after one
	// interval.
	t.Run("skips a runtime Pod without the Supervisor container", func(t *testing.T) {
		t.Parallel()

		pruner := &failingHistoryPruner{}
		retention := newRetention(t, runtimePod("workspace"), pruner)

		wait := retention.Sync(t.Context(), workspace, "ws", nil)
		assert.Equal(t, HistoryPruneInterval, wait)
		assert.Zero(t, pruner.calls.Load(), "no exec into a missing container")
	})

	t.Run("reports an unreachable Supervisor without an error log and waits one interval", func(t *testing.T) {
		t.Parallel()

		pruner := &failingHistoryPruner{err: errors.New(`exec rc-kube bridge: stream Pod exec: unable to upgrade connection: container not found ("rc-kube")`)}
		retention := newRetention(t, runtimePod(RuntimeContainerName), pruner)
		errorLogs := new(atomic.Int32)
		ctx := logr.NewContext(t.Context(), logr.New(errorCountingSink{errors: errorLogs}))

		require.Equal(t, HistoryPruneInterval, retention.Sync(ctx, workspace, "ws", nil))
		require.Equal(t, HistoryPruneInterval, retention.Sync(ctx, workspace, "ws", nil))
		assert.Equal(t, int32(1), pruner.calls.Load(), "a failed prune waits for the next interval")
		assert.Zero(t, errorLogs.Load())
	})
}

func TestPruneSupervisorHistory(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// PruneSupervisorHistory called the Supervisor with the caller's context.
	// The WorkspaceEnvironment phase bounded that call itself, but the
	// Workspace path through HistoryRetention.Sync did not, and the Pod exec
	// under it has no timeout, so a Supervisor that never answered held the
	// Workspace pass until the reconcile context ended.
	//
	// PruneSupervisorHistory now bounds the call with historyPruneTimeout for
	// every caller.
	t.Run("bounds a hung supervisor call", func(t *testing.T) {
		t.Parallel()

		synctest.Test(t, func(t *testing.T) {
			// The bubble's fake clock moves only while every goroutine
			// waits, so the hung call ends at the bound without real waiting.
			start := time.Now()

			PruneSupervisorHistory(context.Background(), blockingHistoryPruner{}, historyWorkspace(), historyRuntimePod(RuntimeContainerName), nil)

			assert.Equal(t, historyPruneTimeout, time.Since(start), "the call returns at the bound")
		})
	})
}
