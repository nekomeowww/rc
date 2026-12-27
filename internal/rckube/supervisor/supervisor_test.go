package supervisor

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	processwire "github.com/nekomeowww/rc/internal/common/process"
)

func TestSupervisorRetainsSSHPreparationFailure(t *testing.T) {
	t.Parallel()
	assertions := assert.New(t)
	requirements := require.New(t)
	stateDirectory := t.TempDir()
	runtimeRoot := t.TempDir()
	supervisor := newTestSupervisor(t, stateDirectory, time.Second, WithRoots("relative-home", t.TempDir(), runtimeRoot))
	request := processwire.StartRequest{
		ID: "ssh-rejected", UID: "ssh-uid", Command: []string{missingStartCommand},
		ExposeCredentials:  true,
		CredentialFiles:    map[string][]byte{"credentials/selected/id": []byte("synthetic-key")},
		SSHConfigFragments: map[string]string{"selected": "Host github.com\n  IdentityFile ${identityFile}\n"},
	}
	failed, err := supervisor.Start(t.Context(), request)
	requirements.NoError(err, "return an observable terminal outcome when SSH preparation fails")
	assertions.Equal(phaseExited, failed.Phase)
	requirements.NotNil(failed.ExitCode)
	assertions.Equal(int32(125), *failed.ExitCode, "distinguish runtime preparation from a Git exit code")
	assertions.Contains(failed.Reason, "SSH config path")
	assertions.Zero(failed.PID, "Git was never launched")
	assertions.NoDirExists(filepath.Join(runtimeRoot, "processes", request.ID))
	assertions.NoFileExists(filepath.Join(runtimeRoot, "credentials", "selected", "id"))

	supervisor.homeDir = t.TempDir()
	retried, err := supervisor.Start(t.Context(), request)
	requirements.NoError(err)
	assertions.Equal(failed, retried, "a duplicate request must not launch after a terminal outcome")

	inspected, err := supervisor.Inspect(request.ID)
	requirements.NoError(err)
	assertions.Equal(failed, inspected)

	requirements.NoError(supervisor.CloseHistory())

	restarted := newTestSupervisor(t, stateDirectory, time.Second)
	_, err = restarted.Start(t.Context(), request)
	requirements.ErrorIs(err, processwire.ErrNotFound, "retain ownership across supervisor restarts")
}

func TestCancelledStartDoesNotClaimIdentity(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	directory := t.TempDir()
	supervisor := newTestSupervisor(t, directory, time.Second)
	request := processwire.StartRequest{ID: "cancelled", UID: "cancelled-uid", Command: []string{missingStartCommand}}
	_, err := supervisor.Start(ctx, request)
	require.ErrorIs(t, err, context.Canceled)
	assert.NoDirExists(t, filepath.Join(directory, request.ID))
	_, err = supervisor.Inspect(request.ID)
	require.ErrorIs(t, err, processwire.ErrNotFound)
	state, err := supervisor.Start(t.Context(), request)
	require.NoError(t, err, "a cancelled unstarted request does not consume the identity")
	assert.Equal(t, phaseExited, state.Phase)
}

func TestStartRejectedAfterShutdown(t *testing.T) {
	t.Parallel()
	stateDir := filepath.Join(t.TempDir(), "state")
	supervisor := New(stateDir, time.Second)
	supervisor.Shutdown()

	_, err := supervisor.Start(t.Context(), processwire.StartRequest{
		ID:      "after-shutdown",
		UID:     "after-shutdown-uid",
		Command: []string{missingStartCommand},
	})
	require.ErrorIs(t, err, ErrSupervisorClosed)

	_, _, err = supervisor.StartDataPlaneProcess(t.Context(), DataPlaneProcessConfig{
		Cmd: missingStartCommand,
	})
	require.ErrorIs(t, err, ErrSupervisorClosed)
	assert.NoDirExists(t, stateDir, "rejected starts after Shutdown must not create state files")
}
