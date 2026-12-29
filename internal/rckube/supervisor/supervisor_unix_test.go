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

package supervisor

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	processwire "github.com/nekomeowww/rc/internal/common/process"
	rckubecreds "github.com/nekomeowww/rc/internal/rckube/credentials"
)

const (
	testProcessUID           = "uid"
	testTrueCommand          = "true"
	testCredentialsVariable  = "RC_CREDENTIALS_DIR"
	testCredentialDataPath   = "credentials/custom/data"
	testGitHubCredentialPath = "credentials/github/token"
)

func TestSupervisorRunsCommandOnceAndPersistsTranscript(t *testing.T) {
	t.Parallel()
	assertions := assert.New(t)
	requirements := require.New(t)
	stateDirectory := t.TempDir()
	supervisor := newTestSupervisor(t, stateDirectory, 100*time.Millisecond)
	request := processwire.StartRequest{
		ID: "process-01", UID: "uid-01", Command: []string{"sh", "-c", "printf 'supervised output'; exit 7"},
		WorkingDirectory: t.TempDir(),
	}

	started, err := supervisor.Start(t.Context(), request)
	requirements.NoError(err, "start command")
	assertions.Equal(phaseRunning, started.Phase, "return after supervisor owns process")
	assertions.Positive(started.PID, "record child PID")

	requirements.Eventually(func() bool {
		state, inspectErr := supervisor.Inspect(request.ID)
		return inspectErr == nil && state.Phase == phaseExited
	}, 3*time.Second, 10*time.Millisecond, "observe command exit")

	finished, err := supervisor.Inspect(request.ID)
	requirements.NoError(err, "inspect exited process")
	requirements.NotNil(finished.ExitCode, "record exit code")
	assertions.Equal(int32(7), *finished.ExitCode, "preserve child exit code")

	owned, err := supervisor.process(request.ID)
	requirements.NoError(err, "get retained process state")
	owned.mu.Lock()
	assertions.Nil(owned.transcript, "close transcript file after process exit")
	owned.mu.Unlock()

	duplicate, err := supervisor.Start(t.Context(), request)
	requirements.NoError(err, "idempotent duplicate start")
	assertions.Equal(finished.PID, duplicate.PID, "return original process instead of rerunning")
	assertions.Equal(finished.ExitCode, duplicate.ExitCode, "return original terminal state")

	var transcript bytes.Buffer

	requirements.NoError(supervisor.Logs(request.ID, &transcript), "read persistent transcript")
	assertions.Equal("supervised output", transcript.String(), "persist exact command output")
}

func TestSupervisorRejectsProcessIDReusedWithAnotherUID(t *testing.T) {
	t.Parallel()
	requirements := require.New(t)
	supervisor := newTestSupervisor(t, t.TempDir(), 100*time.Millisecond)
	request := processwire.StartRequest{ID: "same-id", UID: "first-uid", Command: []string{"sh", "-c", "exit 0"}}
	_, err := supervisor.Start(t.Context(), request)
	requirements.NoError(err, "start original process")
	waitForExit(t, supervisor, request.ID)

	request.UID = "different-uid"
	_, err = supervisor.Start(t.Context(), request)
	requirements.ErrorIs(err, ErrProcessConflict, "process ID cannot identify another CR UID")
}

func TestSupervisorRejectsProcessIDThatEscapesStateDirectory(t *testing.T) {
	t.Parallel()
	supervisor := newTestSupervisor(t, t.TempDir(), 100*time.Millisecond)
	_, err := supervisor.Start(t.Context(), processwire.StartRequest{ID: "../escape", UID: testProcessUID, Command: []string{testTrueCommand}})
	require.EqualError(t, err, "process ID must be one safe path segment")
}

func TestWriteCredentialFilesRejectsParentTraversal(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	err := writeCredentialFiles(root, map[string][]byte{"../outside": []byte("secret")})
	require.Error(t, err)
	assert.NoFileExists(t, filepath.Join(filepath.Dir(root), "outside"))
}

func TestSupervisorDoesNotConsumeIdentityWhenRequestFailsBeforeLaunch(t *testing.T) {
	t.Parallel()
	requirements := require.New(t)
	runtimeRoot := t.TempDir()
	blocked := filepath.Join(runtimeRoot, "processes")
	requirements.NoError(os.WriteFile(blocked, nil, 0o600))

	supervisor := newTestSupervisor(t, t.TempDir(), 100*time.Millisecond, WithRoots(t.TempDir(), t.TempDir(), runtimeRoot))
	request := processwire.StartRequest{ID: "retryable", UID: testProcessUID, Command: []string{testTrueCommand}}
	_, err := supervisor.Start(t.Context(), request)
	requirements.Error(err, "report pre-launch failure")
	requirements.NoError(os.Remove(blocked))

	_, err = supervisor.Start(t.Context(), request)
	requirements.NoError(err, "retry same identity after no child was launched")
}

func TestSupervisorRecordsMissingExecutableAsTerminalCommandFailure(t *testing.T) {
	t.Parallel()
	assertions := assert.New(t)
	requirements := require.New(t)
	stateDirectory := t.TempDir()
	supervisor := newTestSupervisor(t, stateDirectory, 100*time.Millisecond)
	request := processwire.StartRequest{
		ID: "missing-command", UID: testProcessUID, Command: []string{"/definitely/missing/command"},
	}

	failed, err := supervisor.Start(t.Context(), request)
	requirements.NoError(err, "a missing executable is a terminal command outcome")
	requirements.NotNil(failed.ExitCode, "publish a conventional command-not-found exit status")
	assertions.Equal(phaseExited, failed.Phase, "retain an inspectable terminal process")
	assertions.Equal(int32(127), *failed.ExitCode, "use the conventional command-not-found exit status")
	assertions.Contains(failed.Reason, "no such file", "preserve the start failure reason")

	duplicate, err := supervisor.Start(t.Context(), request)
	requirements.NoError(err, "duplicate start returns the retained command failure")
	assertions.Equal(failed, duplicate, "do not retry a terminal command failure")

	var transcript bytes.Buffer

	requirements.NoError(supervisor.Logs(request.ID, &transcript), "read failed command transcript")
	assertions.Contains(transcript.String(), "could not start", "make the failure visible through WorkspaceExec logs")
}

func TestSupervisorBoundsPersistentTranscript(t *testing.T) {
	t.Parallel()
	requirements := require.New(t)
	supervisor := newTestSupervisor(t, t.TempDir(), 100*time.Millisecond, WithMaxTranscriptBytes(16))
	request := processwire.StartRequest{ID: "bounded", UID: testProcessUID, Command: []string{"sh", "-c", "printf 12345678901234567890"}}
	_, err := supervisor.Start(t.Context(), request)
	requirements.NoError(err, "start output producer")
	requirements.Eventually(func() bool {
		state, inspectErr := supervisor.Inspect(request.ID)
		return inspectErr == nil && state.Phase == phaseExited
	}, 3*time.Second, 10*time.Millisecond, "wait for producer")

	var transcript bytes.Buffer

	requirements.NoError(supervisor.Logs(request.ID, &transcript), "read bounded transcript")
	requirements.Equal("1234567890123456", transcript.String(), "serve recorded output only, up to the limit")

	state, err := supervisor.Inspect(request.ID)
	requirements.NoError(err)
	requirements.True(state.TranscriptTruncated, "report truncation in state rather than in the output")

	durable, err := os.ReadFile(filepath.Join(supervisor.stateDir, request.ID, "transcript.log"))
	requirements.NoError(err)
	requirements.Contains(string(durable), "[rc-kube transcript truncated]", "keep the notice in the durable file")
}

func TestSupervisorKeepsCredentialsOutOfPersistentState(t *testing.T) {
	t.Parallel()
	requirements := require.New(t)
	stateDirectory := t.TempDir()
	runtimeRoot := t.TempDir()
	runtimeDirectory := filepath.Join(runtimeRoot, "processes", "credential-scope")
	credentialsRoot := filepath.Join(runtimeRoot, "credentials")
	supervisor := newTestSupervisor(t, stateDirectory, 100*time.Millisecond, WithRoots(t.TempDir(), t.TempDir(), runtimeRoot))
	request := processwire.StartRequest{
		ID: "credential-scope", UID: testProcessUID, Command: []string{"sh", "-c", "cat \"$RC_CREDENTIALS_DIR/github/token\""},
		Environment:       map[string]string{testCredentialsVariable: credentialsRoot},
		ExposeCredentials: true, CredentialFiles: map[string][]byte{testGitHubCredentialPath: []byte("secret")},
	}
	_, err := supervisor.Start(t.Context(), request)
	requirements.NoError(err, "start credential consumer")
	requirements.Eventually(func() bool {
		state, inspectErr := supervisor.Inspect(request.ID)
		return inspectErr == nil && state.Phase == phaseExited
	}, 3*time.Second, 10*time.Millisecond, "wait for credential consumer")

	var transcript bytes.Buffer

	requirements.NoError(supervisor.Logs(request.ID, &transcript), "read consumer output")
	requirements.Equal("secret", transcript.String(), "expose the standard credentials directory")

	_, err = os.Stat(filepath.Join(stateDirectory, request.ID, "credentials"))
	requirements.ErrorIs(err, os.ErrNotExist, "persistent process state never stores credential files")
	_, err = os.Stat(runtimeDirectory)
	requirements.ErrorIs(err, os.ErrNotExist, "remove temporary process credentials after exit")
	_, err = os.Lstat(filepath.Join(credentialsRoot, "github"))
	requirements.ErrorIs(err, os.ErrNotExist, "remove generic credential alias after exit")
}

func TestSupervisorProjectsGenericCredentialsWithPrivatePermissions(t *testing.T) {
	t.Parallel()
	assertions := assert.New(t)
	requirements := require.New(t)
	runtimeRoot := t.TempDir()
	credentialsRoot := filepath.Join(runtimeRoot, "credentials")
	supervisor := newTestSupervisor(t, t.TempDir(), 100*time.Millisecond, WithRoots(t.TempDir(), t.TempDir(), runtimeRoot))
	request := processwire.StartRequest{
		ID: "private-credentials", UID: testProcessUID, Command: []string{"sh", "-c", "sleep 30"},
		ExposeCredentials: true,
		CredentialFiles: map[string][]byte{
			"credentials/github/id":           []byte("private-key"),
			"credentials/github/nested/token": []byte("nested-secret"),
			"credentials/github/known_hosts":  []byte("github.com ssh-ed25519 host-key"),
		},
	}

	_, err := supervisor.Start(t.Context(), request)
	requirements.NoError(err, "start credential consumer")
	t.Cleanup(func() { _, _ = supervisor.Stop(request.ID) })

	credentialDirectory, err := os.Stat(filepath.Join(credentialsRoot, "github"))
	requirements.NoError(err, "stat projected credential directory")
	assertions.Equal(os.FileMode(0o700), credentialDirectory.Mode().Perm(), "keep projected credential directory private")

	identityFile, err := os.Stat(filepath.Join(credentialsRoot, "github", "id"))
	requirements.NoError(err, "stat projected identity file")
	assertions.Equal(os.FileMode(0o600), identityFile.Mode().Perm(), "keep projected identity file private")

	knownHostsFile, err := os.Stat(filepath.Join(credentialsRoot, "github", "known_hosts"))
	requirements.NoError(err, "stat projected known hosts file")
	assertions.Equal(os.FileMode(0o600), knownHostsFile.Mode().Perm(), "keep projected known hosts file private")

	nestedDirectory, err := os.Stat(filepath.Join(credentialsRoot, "github", "nested"))
	requirements.NoError(err, "stat nested projected credential directory")
	assertions.Equal(os.FileMode(0o700), nestedDirectory.Mode().Perm(), "keep nested projected credential directory private")

	nestedFile, err := os.Stat(filepath.Join(credentialsRoot, "github", "nested", "token"))
	requirements.NoError(err, "stat nested projected credential file")
	assertions.Equal(os.FileMode(0o600), nestedFile.Mode().Perm(), "keep nested projected credential file private")

	_, err = supervisor.Stop(request.ID)
	requirements.NoError(err, "stop credential consumer")
}

func TestSupervisorProjectsSSHConfigAndPreservesUserConfiguration(t *testing.T) {
	t.Parallel()
	requirements := require.New(t)
	runtimeRoot := t.TempDir()
	credentialsRoot := filepath.Join(runtimeRoot, "credentials")
	home := t.TempDir()
	sshDirectory := filepath.Join(home, ".ssh")
	sshConfigPath := filepath.Join(sshDirectory, "config")
	requirements.NoError(os.MkdirAll(sshDirectory, 0o700), "create SSH directory")
	requirements.NoError(os.WriteFile(sshConfigPath, []byte("Host existing\n  User existing\n"), 0o600), "create user SSH config")

	supervisor := newTestSupervisor(t, t.TempDir(), 100*time.Millisecond, WithRoots(home, t.TempDir(), runtimeRoot))
	request := processwire.StartRequest{
		ID: "ssh-config", UID: testProcessUID,
		Command: []string{"sh", "-c", "cat \"$SSH_CONFIG\"; cat \"$SSH_FRAGMENT\"; cat \"$RC_CREDENTIALS_DIR/github/id\""},
		Environment: map[string]string{
			testCredentialsVariable: credentialsRoot,
			"SSH_CONFIG":            sshConfigPath,
			"SSH_FRAGMENT":          sshConfigPath + ".d/rc-github.conf",
		},
		ExposeCredentials: true,
		CredentialFiles: map[string][]byte{
			"credentials/github/id":          []byte("private-key"),
			"credentials/github/known_hosts": []byte("github.com ssh-ed25519 host-key"),
		},
		SSHConfigFragments: map[string]string{
			"github": "Host github.com\n  IdentityFile ${identityFile}\n  UserKnownHostsFile ${knownHostsFile}\n",
		},
	}

	_, err := supervisor.Start(t.Context(), request)
	requirements.NoError(err, "start SSH credential consumer")
	requirements.Eventually(func() bool {
		state, inspectErr := supervisor.Inspect(request.ID)
		return inspectErr == nil && state.Phase == phaseExited
	}, 3*time.Second, 10*time.Millisecond, "wait for SSH credential consumer")

	var transcript bytes.Buffer

	requirements.NoError(supervisor.Logs(request.ID, &transcript), "read SSH credential consumer output")
	requirements.Contains(transcript.String(), "Host existing\n  User existing\n", "preserve user SSH configuration")
	requirements.Contains(transcript.String(), "Host *\n  Include "+sshConfigPath+".d/*.conf\n", "load rc-managed SSH fragments")
	requirements.Contains(transcript.String(), "IdentityFile "+credentialsRoot+"/github/id", "render identity file placeholder")
	requirements.Contains(transcript.String(), "UserKnownHostsFile "+credentialsRoot+"/github/known_hosts", "render known hosts placeholder")
	requirements.Contains(transcript.String(), "private-key", "keep identity available while process runs")

	requirements.NoError(ensureSSHConfigInclude(sshConfigPath, sshConfigPath+".d/*.conf"), "reconcile managed include idempotently")
	persistedConfig, err := os.ReadFile(sshConfigPath)
	requirements.NoError(err, "read persistent SSH config")
	requirements.Equal("Host existing\n  User existing\n# rc: managed SSH Credential fragments\nHost *\n  Include "+sshConfigPath+".d/*.conf\n", string(persistedConfig), "retain one managed include")
	_, err = os.Lstat(sshConfigPath + ".d/rc-github.conf")
	requirements.ErrorIs(err, os.ErrNotExist, "remove SSH config fragment after process exit")
	_, err = os.Lstat(filepath.Join(credentialsRoot, "github"))
	requirements.ErrorIs(err, os.ErrNotExist, "remove SSH credential files after process exit")
}

func TestSupervisorProjectsWritableCredentialFileForProcessLifetime(t *testing.T) {
	t.Parallel()
	requirements := require.New(t)
	stateDirectory := t.TempDir()
	runtimeRoot := t.TempDir()
	runtimeDirectory := filepath.Join(runtimeRoot, "processes", "credential-consumer")
	mountPath := filepath.Join(t.TempDir(), ".tool", "credentials.json")
	supervisor := newTestSupervisor(t, stateDirectory, 100*time.Millisecond, WithRoots(t.TempDir(), t.TempDir(), runtimeRoot))
	request := processwire.StartRequest{
		ID: "credential-consumer", UID: testProcessUID,
		Command:          []string{"sh", "-c", "cat \"$CREDENTIAL_FILE\"; printf rotated > \"$CREDENTIAL_FILE\""},
		Environment:      map[string]string{"CREDENTIAL_FILE": mountPath},
		CredentialFiles:  map[string][]byte{testCredentialDataPath: []byte("portable")},
		CredentialMounts: []processwire.CredentialMount{{Source: testCredentialDataPath, Target: mountPath}},
	}

	_, err := supervisor.Start(t.Context(), request)
	requirements.NoError(err, "start native credential consumer")
	requirements.Eventually(func() bool {
		state, inspectErr := supervisor.Inspect(request.ID)
		return inspectErr == nil && state.Phase == phaseExited
	}, 3*time.Second, 10*time.Millisecond, "wait for native credential consumer")

	var transcript bytes.Buffer

	requirements.NoError(supervisor.Logs(request.ID, &transcript), "read native credential consumer output")
	requirements.Equal("portable", transcript.String(), "read projected native credential file")

	_, err = os.Lstat(mountPath)
	requirements.ErrorIs(err, os.ErrNotExist, "remove native credential link after exit")
	_, err = os.Stat(runtimeDirectory)
	requirements.ErrorIs(err, os.ErrNotExist, "remove temporary process credential data after exit")
}

func TestSupervisorDoesNotReplaceExistingCredentialMountTarget(t *testing.T) {
	t.Parallel()
	requirements := require.New(t)
	mountPath := filepath.Join(t.TempDir(), "credentials.json")
	requirements.NoError(os.WriteFile(mountPath, []byte("user-data"), 0o600), "create existing target")

	runtimeRoot := t.TempDir()
	runtimeDirectory := filepath.Join(runtimeRoot, "processes", "credential-conflict")
	supervisor := newTestSupervisor(t, t.TempDir(), 100*time.Millisecond, WithRoots(t.TempDir(), t.TempDir(), runtimeRoot))
	request := processwire.StartRequest{
		ID: "credential-conflict", UID: testProcessUID, Command: []string{testTrueCommand},
		CredentialFiles:  map[string][]byte{testCredentialDataPath: []byte("credential")},
		CredentialMounts: []processwire.CredentialMount{{Source: testCredentialDataPath, Target: mountPath}},
	}

	failed, err := supervisor.Start(t.Context(), request)
	requirements.NoError(err, "retain a rejected mount as a terminal outcome")
	requirements.Equal(phaseExited, failed.Phase)
	requirements.NotEmpty(failed.Reason)

	data, err := os.ReadFile(mountPath)
	requirements.NoError(err, "read preserved target")
	requirements.Equal([]byte("user-data"), data, "preserve an existing user file")

	_, err = os.Stat(runtimeDirectory)
	requirements.ErrorIs(err, os.ErrNotExist, "clean temporary credential data after rejection")
}

// ROOT CAUSE:
//
// When a Process Credential is referenced in Workspace.spec.credentialRefs,
// the Workspace Pod already mounts the Secret at file.MountPath as a read-only
// regular file (SubPath volumeMount, not a symlink). Passing --credential to
// rcctl exec sends a CredentialMount for the same path, and
// prepareCredentialMounts unconditionally called claimCredentialAliasLocked,
// which rejected any existing non-symlink target with exit 125.
//
// The fix reuses an untracked regular file at mount.Target when its bytes
// match the credential source and leaves cleanup untouched so the Pod-mounted
// file stays intact.
func TestCredentialMount(t *testing.T) {
	t.Parallel()

	t.Run("reuses identical pre-existing private read-only regular file", func(t *testing.T) {
		t.Parallel()

		mountPath := filepath.Join(t.TempDir(), "credentials.json")
		require.NoError(t, os.WriteFile(mountPath, []byte("pod-secret"), 0o400), "create pre-existing private read-only credential file")

		runtimeRoot := t.TempDir()
		runtimeDirectory := filepath.Join(runtimeRoot, "processes", "credential-pod-mounted")
		supervisor := newTestSupervisor(t, t.TempDir(), 100*time.Millisecond, WithRoots(t.TempDir(), t.TempDir(), runtimeRoot))
		request := processwire.StartRequest{
			ID:      "credential-pod-mounted",
			UID:     testProcessUID,
			Command: []string{"sh", "-c", "cat \"$CREDENTIAL_FILE\""},
			Environment: map[string]string{
				"CREDENTIAL_FILE": mountPath,
			},
			CredentialFiles: map[string][]byte{
				testCredentialDataPath: []byte("pod-secret"),
			},
			CredentialMounts: []processwire.CredentialMount{
				{
					Source: testCredentialDataPath,
					Target: mountPath,
				},
			},
		}

		_, err := supervisor.Start(t.Context(), request)
		require.NoError(t, err, "start process with pre-existing identical credential file")
		require.Eventually(t, func() bool {
			state, inspectErr := supervisor.Inspect(request.ID)
			return inspectErr == nil && state.Phase == phaseExited
		}, 3*time.Second, 10*time.Millisecond, "wait for process exit")

		finished, err := supervisor.Inspect(request.ID)
		require.NoError(t, err, "inspect exited process")
		require.NotNil(t, finished.ExitCode, "record exit code")
		assert.Equal(t, int32(0), *finished.ExitCode, "process should succeed without credential conflict")
		assert.Empty(t, finished.Reason, "no start failure reason expected")

		var transcript bytes.Buffer

		require.NoError(t, supervisor.Logs(request.ID, &transcript), "read process output")
		assert.Equal(t, "pod-secret", transcript.String(), "process reads pre-existing credential file")

		info, err := os.Lstat(mountPath)
		require.NoError(t, err, "pre-existing credential file must remain after exit")
		assert.True(t, info.Mode().IsRegular(), "pre-existing file remains a regular file")

		data, err := os.ReadFile(mountPath)
		require.NoError(t, err, "read preserved credential file")
		assert.Equal(t, []byte("pod-secret"), data, "preserve pre-existing credential file contents")

		_, err = os.Stat(runtimeDirectory)
		require.ErrorIs(t, err, os.ErrNotExist, "clean temporary process credential data after exit")
	})

	t.Run("refuses to reuse group-or-world-readable pre-existing regular file", func(t *testing.T) {
		t.Parallel()

		mountPath := filepath.Join(t.TempDir(), "credentials.json")
		require.NoError(t, os.WriteFile(mountPath, []byte("pod-secret"), 0o640), "create pre-existing 0640 file")

		supervisor := newTestSupervisor(t, t.TempDir(), 100*time.Millisecond, WithRoots(t.TempDir(), t.TempDir(), t.TempDir()))
		request := processwire.StartRequest{
			ID:      "credential-loose-file",
			UID:     testProcessUID,
			Command: []string{"sh", "-c", "true"},
			CredentialFiles: map[string][]byte{
				testCredentialDataPath: []byte("pod-secret"),
			},
			CredentialMounts: []processwire.CredentialMount{
				{Source: testCredentialDataPath, Target: mountPath},
			},
		}

		_, err := supervisor.Start(t.Context(), request)
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			state, inspectErr := supervisor.Inspect(request.ID)
			return inspectErr == nil && state.Phase == phaseExited
		}, 3*time.Second, 10*time.Millisecond)

		finished, err := supervisor.Inspect(request.ID)
		require.NoError(t, err)
		require.NotNil(t, finished.ExitCode)
		assert.NotEqual(t, int32(0), *finished.ExitCode)
		assert.Contains(t, finished.Reason, "already exists and is not a symbolic link")
	})

	t.Run("preserves Workspace-registered credential symlinks after process exit", func(t *testing.T) {
		t.Parallel()

		homeDir := t.TempDir()
		stagedDir := t.TempDir()
		targetFile := filepath.Join(stagedDir, "id_ed25519")
		require.NoError(t, os.WriteFile(targetFile, []byte("workspace-secret"), 0o600))

		linkPath := filepath.Join(homeDir, ".ssh", "bot")
		require.NoError(t, os.MkdirAll(filepath.Dir(linkPath), 0o700))
		require.NoError(t, os.Symlink(targetFile, linkPath))

		supervisor := newTestSupervisor(
			t,
			t.TempDir(),
			100*time.Millisecond,
			WithRoots(homeDir, t.TempDir(), t.TempDir()),
			WithWorkspaceAliases([]rckubecreds.MaterializedLink{{Link: linkPath, Target: targetFile}}),
		)
		request := processwire.StartRequest{
			ID:      "exec-with-same-cred",
			UID:     testProcessUID,
			Command: []string{"sh", "-c", "cat \"$KEY\""},
			Environment: map[string]string{
				"KEY": linkPath,
			},
			CredentialFiles: map[string][]byte{
				testCredentialDataPath: []byte("workspace-secret"),
			},
			CredentialMounts: []processwire.CredentialMount{
				{Source: testCredentialDataPath, Target: linkPath},
			},
		}

		_, err := supervisor.Start(t.Context(), request)
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			state, inspectErr := supervisor.Inspect(request.ID)
			return inspectErr == nil && state.Phase == phaseExited
		}, 3*time.Second, 10*time.Millisecond)

		finished, err := supervisor.Inspect(request.ID)
		require.NoError(t, err)
		require.NotNil(t, finished.ExitCode)
		assert.Equal(t, int32(0), *finished.ExitCode)

		gotTarget, err := os.Readlink(linkPath)
		require.NoError(t, err, "workspace credential symlink must survive per-process exec exit")
		assert.Equal(t, targetFile, gotTarget)
	})
}

func TestSharedCredentialProjectionSurvivesAnotherProcessExit(t *testing.T) {
	t.Parallel()
	requirements := require.New(t)
	stateDirectory := t.TempDir()
	runtimeRoot := t.TempDir()
	credentialsRoot := filepath.Join(runtimeRoot, "credentials")
	supervisor := newTestSupervisor(t, stateDirectory, 100*time.Millisecond, WithRoots(t.TempDir(), t.TempDir(), runtimeRoot))
	t.Cleanup(supervisor.Shutdown)

	credentialFiles := map[string][]byte{testGitHubCredentialPath: []byte("secret")}
	first := processwire.StartRequest{
		ID: "first", UID: "first-uid", Command: []string{"sh", "-c", "read -r proceed; cat \"$RC_CREDENTIALS_DIR/github/token\""},
		Environment:       map[string]string{testCredentialsVariable: credentialsRoot},
		ExposeCredentials: true, CredentialFiles: credentialFiles, Stdin: true,
	}
	second := processwire.StartRequest{
		ID: "second", UID: "second-uid", Command: []string{testTrueCommand},
		Environment:       map[string]string{testCredentialsVariable: credentialsRoot},
		ExposeCredentials: true, CredentialFiles: credentialFiles,
	}
	_, err := supervisor.Start(t.Context(), first)
	requirements.NoError(err, "start first credential consumer")
	_, err = supervisor.Start(t.Context(), second)
	requirements.NoError(err, "start second credential consumer")
	requirements.Eventually(func() bool {
		state, inspectErr := supervisor.Inspect(second.ID)
		return inspectErr == nil && state.Phase == phaseExited
	}, 3*time.Second, 10*time.Millisecond, "wait for second process")

	_, err = os.Stat(filepath.Join(credentialsRoot, "github", "token"))
	requirements.NoError(err, "retain shared projection while first process is active")

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()

	var transcript bytes.Buffer

	requirements.NoError(supervisor.Attach(ctx, first.ID, "release", bytes.NewBufferString("continue\n"), &transcript, processwire.AttachOptions{}), "release first process after checking shared ownership")
	requirements.Equal("secret", transcript.String(), "first process retains credential after second exits")
}

func TestSupervisorRestartNeverRerunsPersistedProcessIdentity(t *testing.T) {
	t.Parallel()
	requirements := require.New(t)
	stateDirectory := t.TempDir()
	request := processwire.StartRequest{ID: "restart-safe", UID: testProcessUID, Command: []string{testTrueCommand}}
	first := newTestSupervisor(t, stateDirectory, 100*time.Millisecond)
	_, err := first.Start(t.Context(), request)
	requirements.NoError(err, "start original process")
	requirements.Eventually(func() bool {
		state, inspectErr := first.Inspect(request.ID)
		return inspectErr == nil && state.Phase == phaseExited
	}, 3*time.Second, 10*time.Millisecond, "wait for original process")
	requirements.NoError(first.CloseHistory())

	second := newTestSupervisor(t, stateDirectory, 100*time.Millisecond)
	_, err = second.Start(t.Context(), request)
	requirements.ErrorIs(err, processwire.ErrNotFound, "persisted UID becomes lost instead of running twice")
}

func TestProcessOutputDisconnectsSlowClientInsteadOfDroppingBytes(t *testing.T) {
	t.Parallel()
	requirements := require.New(t)
	transcript, err := os.CreateTemp(t.TempDir(), "transcript-")
	requirements.NoError(err, "create transcript")
	t.Cleanup(func() { _ = transcript.Close() })

	slow := &attachClient{data: make(chan []byte, 1), done: make(chan struct{})}
	slow.data <- []byte("pending")

	process := &supervisedProcess{transcript: transcript, clients: map[string]*attachClient{"slow": slow}}

	_, err = (processOutput{process: process}).Write([]byte("new"))
	requirements.NoError(err, "write process output")
	requirements.Empty(process.clients, "remove lagging client")
	requirements.Equal([]byte("pending"), <-slow.data, "never drop bytes already queued")
	_, open := <-slow.done
	requirements.False(open, "signal the lagging client explicitly")
}

func TestProcessOutputWaitsForLosslessClient(t *testing.T) {
	t.Parallel()
	requirements := require.New(t)
	transcript, err := os.CreateTemp(t.TempDir(), "transcript-")
	requirements.NoError(err, "create transcript")
	t.Cleanup(func() { _ = transcript.Close() })

	pipe := &attachClient{data: make(chan []byte), done: make(chan struct{}), lossless: true}
	process := &supervisedProcess{transcript: transcript, clients: map[string]*attachClient{"pipe": pipe}}

	written := make(chan struct{})

	go func() {
		_, _ = (processOutput{process: process}).Write([]byte("chunk"))

		close(written)
	}()

	select {
	case <-written:
		t.Fatal("a lossless client must hold output until it reads")
	case <-time.After(50 * time.Millisecond):
	}

	process.mu.Lock()
	process.mu.Unlock() //nolint:staticcheck // Prove the waiting writer does not hold the lock.
	requirements.Equal([]byte("chunk"), <-pipe.data)
	<-written

	released := make(chan struct{})

	go func() {
		_, _ = (processOutput{process: process}).Write([]byte("unread"))

		close(released)
	}()

	process.mu.Lock()
	process.removeClientLocked("pipe", pipe)
	process.mu.Unlock()

	select {
	case <-released:
	case <-time.After(3 * time.Second):
		t.Fatal("a client that leaves must release a waiting writer")
	}
}

func TestSupervisorDerivesPathsFromLogicalRequest(t *testing.T) {
	t.Parallel()
	requirements := require.New(t)
	home := t.TempDir()
	workspace := t.TempDir()
	runtimeRoot := t.TempDir()
	supervisor := newTestSupervisor(t, t.TempDir(), 100*time.Millisecond, WithRoots(home, workspace, runtimeRoot))
	t.Cleanup(supervisor.Shutdown)

	request := processwire.StartRequest{
		ID: "logical", UID: testProcessUID,
		Command:           []string{"sh", "-c", `printf '%s\n%s\n%s\n' "$PWD" "$CODEX_HOME" "$RC_CREDENTIALS_DIR"; cat "$CODEX_HOME/auth.json"; cat "$RC_CREDENTIALS_DIR/github/token"`},
		DefaultDirectory:  processwire.DefaultDirectoryHome,
		Agent:             &processwire.AgentRef{Type: "codex", Credential: "default"},
		ExposeCredentials: true,
		CredentialFiles: map[string][]byte{
			"agent/auth.json":        []byte("agent-secret\n"),
			testGitHubCredentialPath: []byte("generic-secret\n"),
		},
	}
	_, err := supervisor.Start(t.Context(), request)
	requirements.NoError(err)
	requirements.Eventually(func() bool {
		state, inspectErr := supervisor.Inspect(request.ID)
		return inspectErr == nil && state.Phase == phaseExited
	}, 3*time.Second, 10*time.Millisecond)

	var transcript bytes.Buffer

	requirements.NoError(supervisor.Logs(request.ID, &transcript))
	assert.Contains(t, transcript.String(), home+"\n")
	assert.Contains(t, transcript.String(), filepath.Join(home, ".rc", "agents", "codex", "default")+"\n")
	assert.Contains(t, transcript.String(), filepath.Join(runtimeRoot, "credentials")+"\n")
	assert.Contains(t, transcript.String(), "agent-secret\n")
	assert.Contains(t, transcript.String(), "generic-secret\n")
}

func TestRecentInputControlsSharedTerminalViewport(t *testing.T) {
	t.Parallel()

	process := &supervisedProcess{terminal: recordingTerminal{}, foregroundClient: "first"}
	supervisor := &Supervisor{processes: map[string]*supervisedProcess{"process": process}}
	require.NoError(t, supervisor.Resize("process", "second", 24, 80), "remember background client viewport")
	require.Equal(t, "first", process.foregroundClient, "background resize does not steal foreground")

	var input bytes.Buffer

	_, err := (foregroundWriter{process: process, clientID: "second", target: &input}).Write([]byte("x"))
	require.NoError(t, err, "write client input")
	require.Equal(t, "second", process.foregroundClient, "most recent interaction becomes foreground")
	require.NoError(t, supervisor.Resize("process", "first", 24, 80), "remember previous client viewport without stealing foreground")
	require.Equal(t, "second", process.foregroundClient, "resize alone does not change foreground")
}

type recordingTerminal struct{}

func (recordingTerminal) Resize(int, int) error { return nil }

func TestTerminalAttachStreamsRawPTYBytes(t *testing.T) {
	t.Parallel()
	requirements := require.New(t)
	supervisor := newTestSupervisor(t, t.TempDir(), 100*time.Millisecond)
	request := processwire.StartRequest{
		ID: "raw-terminal", UID: testProcessUID,
		Command: []string{"sh", "-c", "sleep 0.1; printf '\\033[31mraw-color\\033[0m'"}, TTY: true,
	}
	_, err := supervisor.Start(t.Context(), request)
	requirements.NoError(err, "start terminal process")

	var attached bytes.Buffer

	requirements.NoError(supervisor.Attach(context.Background(), request.ID, "viewer", nil, &attached, processwire.AttachOptions{Rows: 24, Columns: 80}), "attach to live terminal stream")
	requirements.Contains(attached.String(), "\x1b[31mraw-color\x1b[0m", "preserve the child PTY ANSI sequence byte-for-byte")
}

func TestTerminalAttachAppliesInitialSizeBeforeForwardingInput(t *testing.T) {
	t.Parallel()
	requirements := require.New(t)
	supervisor := newTestSupervisor(t, t.TempDir(), 100*time.Millisecond)
	request := processwire.StartRequest{
		ID: "initial-size", UID: testProcessUID,
		Command: []string{"sh", "-c", "read line; stty size"}, TTY: true,
	}
	_, err := supervisor.Start(t.Context(), request)
	requirements.NoError(err, "start terminal process")

	var attached bytes.Buffer

	input := bytes.NewBufferString("continue\n")
	requirements.NoError(supervisor.Attach(context.Background(), request.ID, "viewer", input, &attached, processwire.AttachOptions{Rows: 42, Columns: 120}), "attach with local terminal size")
	requirements.Contains(attached.String(), "42 120", "resize the child PTY before forwarding attached input")
}

func TestTerminalProcessDrainsPTYOutputBeforeExit(t *testing.T) {
	t.Parallel()
	requirements := require.New(t)
	supervisor := newTestSupervisor(t, t.TempDir(), 100*time.Millisecond)
	request := processwire.StartRequest{
		ID: "drain-terminal", UID: testProcessUID,
		Command: []string{"sh", "-c", "i=0; while [ $i -lt 4096 ]; do printf '0123456789abcdef'; i=$((i+1)); done; printf 'tail-marker'"}, TTY: true,
	}
	_, err := supervisor.Start(t.Context(), request)
	requirements.NoError(err, "start terminal process")
	requirements.Eventually(func() bool {
		state, inspectErr := supervisor.Inspect(request.ID)
		return inspectErr == nil && state.Phase == phaseExited
	}, 3*time.Second, 10*time.Millisecond, "wait for terminal process")

	var transcript bytes.Buffer

	requirements.NoError(supervisor.Logs(request.ID, &transcript), "read terminal transcript")
	requirements.Contains(transcript.String(), "tail-marker", "drain output buffered by the PTY before reporting process exit")
}
