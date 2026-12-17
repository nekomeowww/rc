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

package needy

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	needyv1 "github.com/nekomeowww/rc/apis/sdk/go/needy/v1"
)

type placementClient struct {
	needyv1.RunServiceClient

	response *needyv1.CheckProfileResponse
	err      error
}

func (c placementClient) CheckProfile(context.Context, *needyv1.CheckProfileRequest, ...grpc.CallOption) (*needyv1.CheckProfileResponse, error) {
	return c.response, c.err
}

type runnerClient struct {
	needyv1.RunnerServiceClient

	response *needyv1.ListRunnersResponse
}

func (c runnerClient) ListRunners(context.Context, *needyv1.ListRunnersRequest, ...grpc.CallOption) (*needyv1.ListRunnersResponse, error) {
	return c.response, nil
}

// ROOT CAUSE:
// CheckProfile readiness findings were ordinary errors and became terminal
// InvalidProfile. Structured runner availability diagnostics now retry, while
// invalid profiles and placement onto the daemon remain terminal refusals.
func TestCheckPlacement(t *testing.T) {
	t.Parallel()

	for _, reason := range []string{"runner.not_found", "runner.not_connected", "runner.offline", "runner.capability_missing", ""} {
		t.Run(reason, func(t *testing.T) {
			t.Parallel()

			daemon := &grpcDaemon{runs: placementClient{response: &needyv1.CheckProfileResponse{
				Actor:    &needyv1.Placement{Runner: "actor"},
				Findings: []*needyv1.ProfileFinding{{Severity: needyv1.FindingSeverity_FINDING_SEVERITY_ERROR, Message: "runner placement refused", Diagnostic: &needyv1.ErrorDiagnostic{Reason: reason}}},
			}}}
			err := daemon.CheckPlacement(context.Background(), "actor: {}")
			require.Error(t, err)

			if reason == "runner.not_found" || reason == "runner.not_connected" || reason == "runner.offline" {
				assert.ErrorIs(t, err, ErrPlacementUnavailable)
			} else {
				assert.NotErrorIs(t, err, ErrPlacementUnavailable)
			}
		})
	}

	t.Run("transport unavailable retries", func(t *testing.T) {
		t.Parallel()

		daemon := &grpcDaemon{runs: placementClient{err: status.Error(codes.Unavailable, "daemon restarting")}}
		assert.ErrorIs(t, daemon.CheckPlacement(context.Background(), "actor: {}"), ErrPlacementUnavailable)
	})
	t.Run("daemon placement is refused", func(t *testing.T) {
		t.Parallel()

		daemon := &grpcDaemon{runs: placementClient{response: &needyv1.CheckProfileResponse{Actor: &needyv1.Placement{}}}}
		err := daemon.CheckPlacement(context.Background(), "actor: {}")
		require.Error(t, err)
		assert.NotErrorIs(t, err, ErrPlacementUnavailable)
	})
}

func TestExecutorRunnerConnected(t *testing.T) {
	t.Parallel()

	runner := &needyv1.Runner{Name: "executor", Status: needyv1.RunnerStatus_RUNNER_STATUS_ONLINE}
	daemon := &grpcDaemon{runners: runnerClient{response: &needyv1.ListRunnersResponse{Runners: []*needyv1.Runner{runner}}}}
	connected, err := daemon.IsExecutorRunnerConnected(context.Background(), runner.GetName())
	require.NoError(t, err)
	assert.False(t, connected, "static credentials alone are insufficient")

	runner.Capabilities = &needyv1.RunnerCapabilities{Executor: []needyv1.ExecutorDriver{needyv1.ExecutorDriver_EXECUTOR_DRIVER_NATIVE}}
	connected, err = daemon.IsExecutorRunnerConnected(context.Background(), runner.GetName())
	require.NoError(t, err)
	assert.True(t, connected)

	runner.Status = needyv1.RunnerStatus_RUNNER_STATUS_OFFLINE
	connected, err = daemon.IsExecutorRunnerConnected(context.Background(), runner.GetName())
	require.NoError(t, err)
	assert.False(t, connected)
}
