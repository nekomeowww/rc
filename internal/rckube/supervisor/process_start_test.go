package supervisor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	processwire "github.com/nekomeowww/rc/internal/common/process"
)

func TestCancellationAfterPreparationRollsBackResources(t *testing.T) {
	t.Parallel()
	directory, runtimeRoot := t.TempDir(), t.TempDir()
	supervisor := newTestSupervisor(t, directory, time.Second, WithRoots(t.TempDir(), t.TempDir(), runtimeRoot))
	request := processwire.StartRequest{
		ID: "prepared", UID: "prepared-uid", Command: []string{missingStartCommand},
		ExposeCredentials:  true,
		CredentialFiles:    map[string][]byte{"credentials/selected/id": []byte("synthetic-key")},
		SSHConfigFragments: map[string]string{"selected": "Host test.invalid\n  IdentityFile ${identityFile}\n"},
	}
	ownerPath := filepath.Join(directory, "owner.uid")
	require.NoError(t, os.WriteFile(ownerPath, []byte(request.UID), 0o600))
	attempt := &processStart{supervisor: supervisor, ownerPath: ownerPath, process: &supervisedProcess{
		state: processwire.State{ID: request.ID, UID: request.UID}, processID: request.ID,
	}}

	supervisor.mu.Lock()
	defer supervisor.mu.Unlock()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	command, err := attempt.prepare(ctx, request)
	require.NoError(t, err)

	credentialPath := filepath.Join(runtimeRoot, "credentials", "selected", "id")
	require.FileExists(t, credentialPath)
	cancel()

	_, err = attempt.launchLocked(ctx, request, command)
	require.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, attempt.process.native)
	assert.Nil(t, attempt.process.transcript)
	assert.NoFileExists(t, ownerPath)
	assert.NoDirExists(t, attempt.process.runtimeDir)

	_, err = os.Lstat(filepath.Dir(credentialPath))
	require.ErrorIs(t, err, os.ErrNotExist, "release the credential alias as well as its contents")
	assert.Empty(t, supervisor.processes)
	assert.Empty(t, supervisor.aliases)
}

func TestStartRollbackCollectsCleanupErrors(t *testing.T) {
	t.Parallel()
	directory := t.TempDir()
	transcript, err := os.CreateTemp(directory, "transcript")
	require.NoError(t, err)
	require.NoError(t, transcript.Close())

	ownerPath := filepath.Join(directory, "occupied-owner")
	require.NoError(t, os.Mkdir(ownerPath, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(ownerPath, "keep"), nil, 0o600))
	removeErr := os.Remove(ownerPath)
	require.Error(t, removeErr)
	attempt := &processStart{supervisor: newTestSupervisor(t, directory, time.Second), ownerPath: ownerPath,
		process: &supervisedProcess{transcript: transcript, processID: "rollback"},
	}
	_, err = attempt.failLocked(context.Canceled, 125)
	require.Error(t, err)
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorIs(t, err, os.ErrClosed, "preserve transcript cleanup failure")
	assert.ErrorIs(t, err, errors.Unwrap(removeErr), "attempt identity cleanup even when close fails")
}
