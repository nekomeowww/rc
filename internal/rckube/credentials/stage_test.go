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

package credentials_test

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	credwire "github.com/nekomeowww/rc/internal/common/credentials"
	rckubecreds "github.com/nekomeowww/rc/internal/rckube/credentials"
)

func TestStageCredentials(t *testing.T) {
	t.Parallel()

	homeDir := t.TempDir()
	sourcesDir := t.TempDir()
	stagedDir := t.TempDir()

	// Pre-create ~/.ssh as loose 0755 and a 0-byte SubPath upgrade stub.
	sshDir := filepath.Join(homeDir, ".ssh")
	require.NoError(t, os.MkdirAll(sshDir, 0o755))
	require.NoError(t, os.Chmod(sshDir, 0o755))
	keyTarget := filepath.Join(sshDir, "bot-ssh")
	require.NoError(t, os.WriteFile(keyTarget, nil, 0o644))

	// Write raw Secret sources (simulating kubelet 0440 Secret volume).
	require.NoError(t, os.MkdirAll(filepath.Join(sourcesDir, "0"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(sourcesDir, "0", "id_key"), []byte("PRIVATE-KEY"), 0o440))
	require.NoError(t, os.WriteFile(filepath.Join(sourcesDir, "0", "known_hosts"), []byte("github.com ssh-ed25519 AAAA"), 0o440))

	khTarget := filepath.Join(sshDir, "bot-ssh.known_hosts")
	manifest := credwire.StagingManifest{
		SourcesDir: sourcesDir,
		Files: []credwire.StagedFile{
			{Source: "0/id_key", Target: keyTarget, Mode: 0o600},
			{Source: "0/known_hosts", Target: khTarget, Mode: 0o600},
		},
		SSHFragments: []credwire.SSHConfigFragment{
			{
				Name:           "bot-ssh",
				IdentityFile:   keyTarget,
				KnownHostsFile: khTarget,
				Config:         "Host github.com\n  IdentityFile ${identityFile}\n  UserKnownHostsFile ${knownHostsFile}\n  IdentitiesOnly yes",
			},
		},
	}

	links, err := rckubecreds.Stage(homeDir, stagedDir, manifest)
	require.NoError(t, err)
	require.Len(t, links, 3)

	// Verify symlink points to 0600 file in stagedDir.
	resolvedKey, err := os.Readlink(keyTarget)
	require.NoError(t, err)
	assert.Equal(t, stagedDir, filepath.Dir(filepath.Dir(filepath.Dir(resolvedKey))))

	data, err := os.ReadFile(keyTarget)
	require.NoError(t, err)
	assert.Equal(t, "PRIVATE-KEY", string(data))

	if runtime.GOOS != "windows" {
		keyInfo, err := os.Stat(keyTarget)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), keyInfo.Mode().Perm())

		sshDirInfo, err := os.Stat(sshDir)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o700), sshDirInfo.Mode().Perm())

		cfgInfo, err := os.Stat(filepath.Join(sshDir, "config"))
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), cfgInfo.Mode().Perm())
	}

	// Verify SSH config include and rc_workspace_bot-ssh.conf fragment.
	cfgData, err := os.ReadFile(filepath.Join(sshDir, "config"))
	require.NoError(t, err)
	assert.Contains(t, string(cfgData), "Include "+filepath.ToSlash(filepath.Join(sshDir, "config.d", "*.conf")))

	fragLink := filepath.Join(sshDir, "config.d", "rc_workspace_bot-ssh.conf")
	fragData, err := os.ReadFile(fragLink)
	require.NoError(t, err)
	assert.Contains(t, string(fragData), "IdentityFile "+filepath.ToSlash(keyTarget))
	assert.Contains(t, string(fragData), "UserKnownHostsFile "+filepath.ToSlash(khTarget))

	// Re-running Stage is idempotent.
	links2, err := rckubecreds.Stage(homeDir, stagedDir, manifest)
	require.NoError(t, err)
	assert.Equal(t, links, links2)

	// Removing all credentials prunes stale symlinks (including config.d).
	require.NoError(t, rckubecreds.PruneStale(homeDir))

	_, err = os.Lstat(keyTarget)
	require.ErrorIs(t, err, os.ErrNotExist)
	_, err = os.Lstat(fragLink)
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestStageRefusesNonEmptyRegularUserFile(t *testing.T) {
	t.Parallel()

	homeDir := t.TempDir()
	sourcesDir := t.TempDir()
	stagedDir := t.TempDir()

	target := filepath.Join(homeDir, ".ssh", "existing")
	require.NoError(t, os.MkdirAll(filepath.Dir(target), 0o700))
	require.NoError(t, os.WriteFile(target, []byte("user-owned-key"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(sourcesDir, "k"), []byte("secret-key"), 0o440))

	_, err := rckubecreds.Stage(homeDir, stagedDir, credwire.StagingManifest{
		SourcesDir: sourcesDir,
		Files:      []credwire.StagedFile{{Source: "k", Target: target, Mode: 0o600}},
	})
	require.ErrorContains(t, err, "already exists and is not a symbolic link")
}
