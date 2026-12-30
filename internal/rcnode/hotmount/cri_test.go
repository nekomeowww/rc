//go:build !windows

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

package hotmountctrl

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	runtimeapi "k8s.io/cri-api/pkg/apis/runtime/v1"
)

// testExecCommand is a command that the fake runtimes never run.
var testExecCommand = []string{"revalidate"}

// blockingRuntime is a CRI runtime service that never answers: each call
// waits until its context ends.
type blockingRuntime struct {
	runtimeapi.RuntimeServiceClient
}

func (blockingRuntime) ContainerStatus(ctx context.Context, _ *runtimeapi.ContainerStatusRequest, _ ...grpc.CallOption) (*runtimeapi.ContainerStatusResponse, error) {
	<-ctx.Done()

	return nil, ctx.Err()
}

func (blockingRuntime) ExecSync(ctx context.Context, _ *runtimeapi.ExecSyncRequest, _ ...grpc.CallOption) (*runtimeapi.ExecSyncResponse, error) {
	<-ctx.Done()

	return nil, ctx.Err()
}

// deadlineRuntime records the deadline of each call's context.
type deadlineRuntime struct {
	runtimeapi.RuntimeServiceClient

	deadline time.Time
	ok       bool
}

func (r *deadlineRuntime) ContainerStatus(ctx context.Context, _ *runtimeapi.ContainerStatusRequest, _ ...grpc.CallOption) (*runtimeapi.ContainerStatusResponse, error) {
	r.deadline, r.ok = ctx.Deadline()

	return &runtimeapi.ContainerStatusResponse{Info: map[string]string{"info": `{"pid":42}`}}, nil
}

func (r *deadlineRuntime) ExecSync(ctx context.Context, _ *runtimeapi.ExecSyncRequest, _ ...grpc.CallOption) (*runtimeapi.ExecSyncResponse, error) {
	r.deadline, r.ok = ctx.Deadline()

	return &runtimeapi.ExecSyncResponse{}, nil
}

// ROOT CAUSE:
//
// CRIClient passed the pass context, which has no deadline, straight to the
// CRI calls, and ExecSync relied on the runtime to honor its own timeout. A
// runtime that never answered blocked the single worker while it held the
// bus lock, so every later pass and every CSI publish and unpublish on the
// node hung.
//
// Each CRI call now carries its own deadline.
func TestCRIClient(t *testing.T) {
	t.Parallel()

	t.Run("bounds ExecSync by the command timeout plus a grace period", func(t *testing.T) {
		t.Parallel()

		service := new(deadlineRuntime)
		client := &CRIClient{service: service}

		before := time.Now()
		_, err := client.ExecSync(t.Context(), "container", testExecCommand, execTimeout)
		require.NoError(t, err)

		require.True(t, service.ok, "the call has a deadline")
		assert.WithinRange(t, service.deadline, before.Add(execTimeout), time.Now().Add(execTimeout+execDeadlineGrace))
	})

	t.Run("bounds ContainerPID", func(t *testing.T) {
		t.Parallel()

		service := new(deadlineRuntime)
		client := &CRIClient{service: service}

		pid, err := client.ContainerPID(t.Context(), "container")
		require.NoError(t, err)
		assert.Equal(t, 42, pid)

		require.True(t, service.ok, "the call has a deadline")
		assert.WithinDuration(t, time.Now().Add(statusTimeout), service.deadline, time.Second)
	})

	t.Run("returns when the runtime never answers", func(t *testing.T) {
		t.Parallel()

		client := &CRIClient{service: blockingRuntime{}}

		done := make(chan error, 1)
		go func() {
			_, err := client.ExecSync(t.Context(), "container", testExecCommand, 10*time.Millisecond)
			done <- err
		}()

		select {
		case err := <-done:
			require.ErrorIs(t, err, context.DeadlineExceeded)
		case <-time.After(execDeadlineGrace + 5*time.Second):
			t.Fatal("ExecSync did not return")
		}
	})
}
