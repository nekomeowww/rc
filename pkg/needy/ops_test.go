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
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	needyv1 "github.com/nekomeowww/rc/apis/sdk/go/needy/v1"
	"github.com/nekomeowww/rc/pkg/needy/profile"
)

const testRunID = "run-1"

type stubDaemon struct {
	checkPlacementErr error
	connected         bool
	connectedErr      error
	mintCredential    string
	mintErr           error
	revokeErr         error
	revokedRunners    []string
	createRunResult   Run
	createRunErr      error
	createRunCalls    int
	getRunResult      Run
	getRunErr         error
	stopRunErr        error
	stoppedRunIDs     []string
	stoppedGrace      time.Duration
	closed            bool
	closeErr          error
}

func (s *stubDaemon) CheckPlacement(_ context.Context, _ string) error {
	return s.checkPlacementErr
}

func (s *stubDaemon) IsActorRunnerConnected(_ context.Context, _ string) (bool, error) {
	return s.connected, s.connectedErr
}

func (s *stubDaemon) IsExecutorRunnerConnected(_ context.Context, _ string) (bool, error) {
	return s.connected, s.connectedErr
}

func (s *stubDaemon) MintRunnerCredential(_ context.Context, _ string, _ time.Duration) (string, error) {
	return s.mintCredential, s.mintErr
}

func (s *stubDaemon) RevokeRunnerCredential(_ context.Context, name string) error {
	s.revokedRunners = append(s.revokedRunners, name)
	return s.revokeErr
}

func (s *stubDaemon) CreateRun(_ context.Context, _ RunSpec) (Run, error) {
	s.createRunCalls++
	return s.createRunResult, s.createRunErr
}

func (s *stubDaemon) GetRun(_ context.Context, _ string) (Run, error) {
	return s.getRunResult, s.getRunErr
}

func (s *stubDaemon) StopRun(_ context.Context, id string, grace time.Duration) error {
	s.stoppedRunIDs = append(s.stoppedRunIDs, id)
	s.stoppedGrace = grace

	return s.stopRunErr
}

func (s *stubDaemon) Close() error {
	s.closed = true
	return s.closeErr
}

func TestComposeLaunchProfiles(t *testing.T) {
	t.Parallel()

	base := `extends: builtin:opencode
actor:
  env:
    FROM_BASE: base-value
executors:
  ws:
    driver: native
`

	t.Run("composes run profile with secrets and placement profile without ActorEnv", func(t *testing.T) {
		t.Parallel()

		profiles, err := NewLaunchProfilesFromString(
			base,
			WithActorRunner(testActorRunnerName),
			WithActorEnv(map[string]string{
				testAPIKeyEnv: "super-secret",
			}),
			WithExecutors(map[string]ExecutorBinding{
				"ws": {Runner: testWorkspaceRunner},
			}),
		)
		require.NoError(t, err)
		require.NotNil(t, profiles)

		runProfile, err := profile.Decode([]byte(profiles.RunYAML))
		require.NoError(t, err)
		assert.Equal(t, "super-secret", runProfile.Actor.Env[testAPIKeyEnv])
		assert.Equal(t, "base-value", runProfile.Actor.Env["FROM_BASE"])

		placementProfile, err := profile.Decode([]byte(profiles.PlacementYAML))
		require.NoError(t, err)
		assert.NotContains(t, placementProfile.Actor.Env, testAPIKeyEnv)
		assert.Equal(t, "base-value", placementProfile.Actor.Env["FROM_BASE"])
		assert.Equal(t, &profile.RunnerSelector{Name: testActorRunnerName}, placementProfile.Actor.Runner)
		assert.Equal(t, &profile.RunnerSelector{Name: testWorkspaceRunner}, placementProfile.Executors["ws"].Runner)
	})

	t.Run("returns nil on invalid profile", func(t *testing.T) {
		t.Parallel()

		profiles, err := NewLaunchProfilesFromString("actor: {", WithActorRunner(testActorRunnerName))
		require.Error(t, err)
		assert.Nil(t, profiles)
	})

	t.Run("reuses placement YAML when ActorEnv is empty", func(t *testing.T) {
		t.Parallel()

		profiles, err := NewLaunchProfilesFromString(
			base,
			WithActorRunner(testActorRunnerName),
			WithExecutors(map[string]ExecutorBinding{
				"ws": {Runner: testWorkspaceRunner},
			}),
		)
		require.NoError(t, err)
		require.NotNil(t, profiles)
		assert.Equal(t, profiles.PlacementYAML, profiles.RunYAML)
	})
}

func TestBridgeDialEndpoint(t *testing.T) {
	t.Parallel()

	command := BridgeDialEndpoint("192.0.2.5", 7788)
	assert.Contains(t, command, "exec:node -e '")
	assert.Contains(t, command, " 192.0.2.5 7788")
}

func TestRunHelpers(t *testing.T) {
	t.Parallel()

	zero := int32(0)
	one := int32(1)

	t.Run("running run", func(t *testing.T) {
		t.Parallel()

		run := Run{
			State:      needyv1.RunState_RUN_STATE_RUNNING,
			ActorState: needyv1.ActorState_ACTOR_STATE_READY,
		}
		assert.Equal(t, "RUNNING", run.StateName())
		assert.Equal(t, "READY", run.ActorStateName())
		assert.False(t, run.IsTerminal())
		assert.False(t, run.IsFailed())
		assert.False(t, run.IsStopped())
		assert.False(t, run.IsSucceeded())
	})

	t.Run("finished with exit code zero", func(t *testing.T) {
		t.Parallel()

		run := Run{
			State:    needyv1.RunState_RUN_STATE_FINISHED,
			ExitCode: &zero,
		}
		assert.Equal(t, "FINISHED", run.StateName())
		assert.True(t, run.IsTerminal())
		assert.False(t, run.IsFailed())
		assert.False(t, run.IsStopped())
		assert.True(t, run.IsSucceeded())
	})

	t.Run("finished with non-zero exit code", func(t *testing.T) {
		t.Parallel()

		run := Run{
			State:    needyv1.RunState_RUN_STATE_FINISHED,
			ExitCode: &one,
		}
		assert.True(t, run.IsTerminal())
		assert.False(t, run.IsSucceeded())
	})

	t.Run("failed run", func(t *testing.T) {
		t.Parallel()

		run := Run{
			State:    needyv1.RunState_RUN_STATE_FAILED,
			ExitCode: &zero,
		}
		assert.True(t, run.IsTerminal())
		assert.True(t, run.IsFailed())
		assert.False(t, run.IsStopped())
		assert.False(t, run.IsSucceeded())
	})

	t.Run("stopped run", func(t *testing.T) {
		t.Parallel()

		run := Run{
			State:    needyv1.RunState_RUN_STATE_STOPPED,
			ExitCode: &zero,
		}
		assert.True(t, run.IsTerminal())
		assert.False(t, run.IsFailed())
		assert.True(t, run.IsStopped())
		assert.False(t, run.IsSucceeded())
	})
}

func TestClientGetRun(t *testing.T) {
	t.Parallel()

	t.Run("returns run pointer on success", func(t *testing.T) {
		t.Parallel()

		stub := &stubDaemon{getRunResult: Run{ID: testRunID, State: needyv1.RunState_RUN_STATE_RUNNING}}
		client := NewClient(stub, WithCallTimeout(time.Second))

		run, err := client.GetRun(context.Background(), testRunID)
		require.NoError(t, err)
		require.NotNil(t, run)
		assert.Equal(t, testRunID, run.ID)
	})

	t.Run("returns nil pointer on error", func(t *testing.T) {
		t.Parallel()

		stub := &stubDaemon{getRunErr: ErrNotFound}
		client := NewClient(stub)

		run, err := client.GetRun(context.Background(), "run-missing")
		require.ErrorIs(t, err, ErrNotFound)
		assert.Nil(t, run)
	})
}

func TestClientEnsureRun(t *testing.T) {
	t.Parallel()

	t.Run("reuses existing run without creating", func(t *testing.T) {
		t.Parallel()

		stub := &stubDaemon{getRunResult: Run{ID: "existing-run"}}
		client := NewClient(stub)

		run, err := client.EnsureRun(context.Background(), RunSpec{Name: testActorRunnerName})
		require.NoError(t, err)
		require.NotNil(t, run)
		assert.Equal(t, "existing-run", run.ID)
		assert.Equal(t, 0, stub.createRunCalls)
	})

	t.Run("creates run when lookup returns ErrNotFound", func(t *testing.T) {
		t.Parallel()

		stub := &stubDaemon{
			getRunErr:       ErrNotFound,
			createRunResult: Run{ID: "created-run"},
		}
		client := NewClient(stub, WithCreateTimeout(time.Minute))

		run, err := client.EnsureRun(context.Background(), RunSpec{Name: testActorRunnerName})
		require.NoError(t, err)
		require.NotNil(t, run)
		assert.Equal(t, "created-run", run.ID)
		assert.Equal(t, 1, stub.createRunCalls)
	})

	t.Run("returns nil on lookup error", func(t *testing.T) {
		t.Parallel()

		stub := &stubDaemon{getRunErr: ErrUnauthenticated}
		client := NewClient(stub)

		run, err := client.EnsureRun(context.Background(), RunSpec{Name: testActorRunnerName})
		require.ErrorIs(t, err, ErrUnauthenticated)
		assert.Nil(t, run)
		assert.Equal(t, 0, stub.createRunCalls)
	})

	t.Run("returns nil on create error", func(t *testing.T) {
		t.Parallel()

		boom := errors.New("create failed")
		stub := &stubDaemon{
			getRunErr:    ErrNotFound,
			createRunErr: boom,
		}
		client := NewClient(stub)

		run, err := client.EnsureRun(context.Background(), RunSpec{Name: testActorRunnerName})
		require.ErrorIs(t, err, boom)
		require.ErrorContains(t, err, "create run")
		assert.Nil(t, run)
		assert.Equal(t, 1, stub.createRunCalls)
	})
}

func TestClientClose(t *testing.T) {
	t.Parallel()

	t.Run("Success", func(t *testing.T) {
		t.Parallel()

		stub := &stubDaemon{}
		client := NewClient(stub)

		require.NoError(t, client.Close())
		assert.True(t, stub.closed)
	})

	t.Run("Error", func(t *testing.T) {
		t.Parallel()

		boom := errors.New("close failed")
		stub := &stubDaemon{closeErr: boom}
		client := NewClient(stub)

		err := client.Close()
		require.ErrorIs(t, err, boom)
		require.ErrorContains(t, err, "close daemon client")
		assert.True(t, stub.closed)
	})
}

func TestClientIsActorRunnerConnected(t *testing.T) {
	t.Parallel()

	t.Run("Connected", func(t *testing.T) {
		t.Parallel()

		stub := &stubDaemon{connected: true}
		client := NewClient(stub)

		online, err := client.IsActorRunnerConnected(context.Background(), testActorRunnerName)
		require.NoError(t, err)
		assert.True(t, online)
	})

	t.Run("Disconnected", func(t *testing.T) {
		t.Parallel()

		stub := &stubDaemon{connected: false}
		client := NewClient(stub)

		online, err := client.IsActorRunnerConnected(context.Background(), testActorRunnerName)
		require.NoError(t, err)
		assert.False(t, online)
	})

	t.Run("Error", func(t *testing.T) {
		t.Parallel()

		boom := errors.New("rpc timeout")
		stub := &stubDaemon{connectedErr: boom}
		client := NewClient(stub)

		online, err := client.IsActorRunnerConnected(context.Background(), testActorRunnerName)
		require.ErrorIs(t, err, boom)
		require.ErrorContains(t, err, "check actor runner connected")
		assert.False(t, online)
	})
}

func TestClientCheckPlacement(t *testing.T) {
	t.Parallel()

	t.Run("Success", func(t *testing.T) {
		t.Parallel()

		stub := &stubDaemon{}
		client := NewClient(stub)

		require.NoError(t, client.CheckPlacement(context.Background(), "extends: builtin:codex\n"))
	})

	t.Run("Error", func(t *testing.T) {
		t.Parallel()

		boom := errors.New("invalid placement")
		stub := &stubDaemon{checkPlacementErr: boom}
		client := NewClient(stub)

		err := client.CheckPlacement(context.Background(), "extends: builtin:codex\n")
		require.ErrorIs(t, err, boom)
		require.ErrorContains(t, err, "check placement")
	})
}

func TestClientRevokeCredentialIfPresent(t *testing.T) {
	t.Parallel()

	t.Run("Success", func(t *testing.T) {
		t.Parallel()

		stub := &stubDaemon{}
		client := NewClient(stub)

		require.NoError(t, client.RevokeCredentialIfPresent(context.Background(), testActorRunnerName))
		assert.Equal(t, []string{testActorRunnerName}, stub.revokedRunners)
	})

	t.Run("IgnoresNotFound", func(t *testing.T) {
		t.Parallel()

		stub := &stubDaemon{revokeErr: ErrNotFound}
		client := NewClient(stub)

		require.NoError(t, client.RevokeCredentialIfPresent(context.Background(), testActorRunnerName))
		assert.Equal(t, []string{testActorRunnerName}, stub.revokedRunners)
	})

	t.Run("WrapsRealError", func(t *testing.T) {
		t.Parallel()

		boom := errors.New("revoke failed")
		stub := &stubDaemon{revokeErr: boom}
		client := NewClient(stub)

		err := client.RevokeCredentialIfPresent(context.Background(), testActorRunnerName)
		require.ErrorIs(t, err, boom)
		require.ErrorContains(t, err, "revoke runner credential")
	})
}

func TestClientMintFreshCredential(t *testing.T) {
	t.Parallel()

	t.Run("revokes stale credential ignoring ErrNotFound then mints", func(t *testing.T) {
		t.Parallel()

		stub := &stubDaemon{
			revokeErr:      ErrNotFound,
			mintCredential: "needy-runner.actor-1.token",
		}
		client := NewClient(stub)

		cred, err := client.MintFreshCredential(context.Background(), testActorRunnerName, time.Hour)
		require.NoError(t, err)
		assert.Equal(t, "needy-runner.actor-1.token", cred)
		assert.Equal(t, []string{testActorRunnerName}, stub.revokedRunners)
	})

	t.Run("fails when revoke returns unexpected error", func(t *testing.T) {
		t.Parallel()

		boom := errors.New("rpc unavailable")
		stub := &stubDaemon{revokeErr: boom}
		client := NewClient(stub)

		cred, err := client.MintFreshCredential(context.Background(), testActorRunnerName, time.Hour)
		require.ErrorIs(t, err, boom)
		assert.Empty(t, cred)
	})

	t.Run("fails when mint returns error", func(t *testing.T) {
		t.Parallel()

		boom := errors.New("mint denied")
		stub := &stubDaemon{mintErr: boom}
		client := NewClient(stub)

		cred, err := client.MintFreshCredential(context.Background(), testActorRunnerName, time.Hour)
		require.ErrorIs(t, err, boom)
		require.ErrorContains(t, err, "mint runner credential")
		assert.Empty(t, cred)
	})
}

func TestClientStopRunIfPresent(t *testing.T) {
	t.Parallel()

	t.Run("Success", func(t *testing.T) {
		t.Parallel()

		stub := &stubDaemon{}
		client := NewClient(stub, WithStopGrace(5*time.Second))

		require.NoError(t, client.StopRunIfPresent(context.Background(), testRunID))
		assert.Equal(t, []string{testRunID}, stub.stoppedRunIDs)
		assert.Equal(t, 5*time.Second, stub.stoppedGrace)
	})

	t.Run("ignores ErrNotFound", func(t *testing.T) {
		t.Parallel()

		stub := &stubDaemon{stopRunErr: ErrNotFound}
		client := NewClient(stub, WithStopGrace(5*time.Second))

		err := client.StopRunIfPresent(context.Background(), testRunID)
		require.NoError(t, err)
		assert.Equal(t, []string{testRunID}, stub.stoppedRunIDs)
		assert.Equal(t, 5*time.Second, stub.stoppedGrace)
	})

	t.Run("propagates other errors", func(t *testing.T) {
		t.Parallel()

		stub := &stubDaemon{stopRunErr: ErrUnauthenticated}
		client := NewClient(stub)

		err := client.StopRunIfPresent(context.Background(), testRunID)
		require.ErrorIs(t, err, ErrUnauthenticated)
	})
}

func BenchmarkComposeLaunchProfiles(b *testing.B) {
	base := `extends: builtin:opencode
actor:
  workspace:
    from: "executor:ws:~/project"
executors:
  ws:
    driver: native
commands:
  - match: "**"
    to: ws
`
	opts := []ProfileOption{
		WithActorRunner(testActorRunnerName),
		WithActorEnv(map[string]string{
			testAPIKeyEnv: testSecretValue,
		}),
		WithExecutors(map[string]ExecutorBinding{
			"ws":     {Runner: testWorkspaceRunner},
			"bridge": {Endpoint: BridgeDialEndpoint("192.0.2.5", 7788)},
		}),
	}

	b.ReportAllocs()

	for b.Loop() {
		profiles, err := NewLaunchProfilesFromString(base, opts...)
		if err != nil {
			b.Fatal(err)
		}

		_ = profiles
	}
}

func BenchmarkBridgeDialEndpoint(b *testing.B) {
	b.ReportAllocs()

	for b.Loop() {
		_ = BridgeDialEndpoint("192.0.2.5", 7788)
	}
}
