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

package storagearchive

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
)

func TestKopiaPushScript(t *testing.T) {
	t.Parallel()

	assert.Contains(t, kopiaPushScript, "--keep-latest=5")

	if goruntime.GOOS == "windows" {
		t.Skip("POSIX /bin/sh archive script runs in Linux containers only")
	}

	runPushScript := func(t *testing.T, homeDir string, existingSnapshotsJSON string) (string, string, error) {
		t.Helper()

		binDir := t.TempDir()
		logFile := filepath.Join(binDir, "kopia.log")
		stubPath := filepath.Join(binDir, "kopia")
		stubScript := `#!/bin/sh
printf '%s\n' "$*" >> "` + logFile + `"
if [ "$1" = "snapshot" ] && [ "$2" = "list" ]; then
  printf '%s\n' '` + existingSnapshotsJSON + `'
  exit 0
fi
if [ "$1" = "snapshot" ] && [ "$2" = "create" ]; then
  printf '{}\n'
  exit 0
fi
exit 0
`
		require.NoError(t, os.WriteFile(stubPath, []byte(stubScript), 0o755))

		cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", pushCommand())
		cmd.Env = []string{
			"PATH=" + binDir + ":" + os.Getenv("PATH"),
			"ARCHIVE_BUCKET=test-bucket",
			"ARCHIVE_REGION=us-east-2",
			"ARCHIVE_PREFIX=cluster/ns/ws/",
			"ARCHIVE_HOME_DIR=" + homeDir,
		}

		out, err := cmd.CombinedOutput()
		logBytes, _ := os.ReadFile(logFile)

		return string(out), string(logBytes), err
	}

	t.Run("refuses to archive empty home over existing snapshot", func(t *testing.T) {
		t.Parallel()

		homeDir := t.TempDir()
		require.NoError(t, os.Mkdir(filepath.Join(homeDir, "lost+found"), 0o755))

		out, kopiaLog, err := runPushScript(t, homeDir, `[{"id":"snap-existing-1"}]`)
		require.Error(t, err)
		assert.Contains(t, out, "refusing to archive empty")
		assert.Contains(t, out, "snap-existing-1")
		assert.NotContains(t, kopiaLog, "snapshot create")
	})

	t.Run("allows initial snapshot of empty home when repo has no snapshots", func(t *testing.T) {
		t.Parallel()

		homeDir := t.TempDir()
		_, kopiaLog, err := runPushScript(t, homeDir, `[]`)
		require.NoError(t, err)
		assert.Contains(t, kopiaLog, "snapshot create")
	})

	t.Run("archives home containing dotfiles over existing snapshot", func(t *testing.T) {
		t.Parallel()

		homeDir := t.TempDir()
		require.NoError(t, os.Mkdir(filepath.Join(homeDir, "lost+found"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(homeDir, ".bashrc"), []byte("# bashrc\n"), 0o600))

		_, kopiaLog, err := runPushScript(t, homeDir, `[{"id":"snap-existing-1"}]`)
		require.NoError(t, err)
		assert.Contains(t, kopiaLog, "snapshot create")
		assert.NotContains(t, kopiaLog, "snapshot list")
	})
}

func TestKopiaScriptFlags(t *testing.T) {
	t.Parallel()

	t.Run("restore script bounds content and metadata caches and disables file logging", func(t *testing.T) {
		t.Parallel()

		cmd := restoreCommand()
		assert.Contains(t, cmd, "--disable-file-logging")
		assert.Contains(t, cmd, `--content-cache-size-mb="${ARCHIVE_KOPIA_CONTENT_CACHE_MB:-64}"`)
		assert.Contains(t, cmd, `--content-cache-size-limit-mb="${ARCHIVE_KOPIA_CONTENT_CACHE_MB:-64}"`)
		assert.Contains(t, cmd, `--metadata-cache-size-mb="${ARCHIVE_KOPIA_METADATA_CACHE_MB:-128}"`)
		assert.Contains(t, cmd, `--metadata-cache-size-limit-mb="${ARCHIVE_KOPIA_METADATA_CACHE_MB:-128}"`)
		assert.Contains(t, cmd, `kopia repository connect s3 "$@"`)
		assert.Contains(t, cmd, `kopia snapshot restore --disable-file-logging`)
	})

	t.Run("push script sets policy only on create and ignores cache dirs", func(t *testing.T) {
		t.Parallel()

		cmd := pushCommand()
		assert.Contains(t, cmd, "if ! kopia repository connect s3 \"$@\"; then")
		assert.Contains(t, cmd, "kopia repository create s3 \"$@\"")
		assert.Contains(t, cmd, "--ignore-cache-dirs=true")
	})
}

func TestBlockArchiveScripts(t *testing.T) {
	t.Parallel()

	if goruntime.GOOS == string(corev1.Windows) {
		t.Skip("POSIX shell script test requires Unix /bin/sh")
	}

	writeStub := func(t *testing.T, dir, name, body string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755))
	}

	t.Run("push succeeds with repaired fsck and custom endpoint", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		binDir := filepath.Join(tmpDir, "bin")
		require.NoError(t, os.MkdirAll(binDir, 0o755))

		s3Out := filepath.Join(tmpDir, "uploaded.pcl.zst")
		awsArgsFile := filepath.Join(tmpDir, "aws.args")
		termLog := filepath.Join(tmpDir, "termination-log")

		writeStub(t, binDir, "e2fsck", "exit 1")
		writeStub(t, binDir, "partclone.ext4", `printf 'PARTCLONE-EXT4-PAYLOAD'`)
		writeStub(t, binDir, "zstd", `cat`)
		writeStub(t, binDir, "aws", fmt.Sprintf(`if [ "$2" = "cp" ]; then printf '%%s\n' "$*" > %q; cat > %q; fi`, awsArgsFile, s3Out))

		cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", blockPushScript)

		cmd.Env = append(os.Environ(),
			"PATH="+binDir+":"+os.Getenv("PATH"),
			"ARCHIVE_BUCKET=example-bucket",
			"ARCHIVE_REGION=us-east-2",
			"ARCHIVE_PREFIX=cluster/ns/ws/",
			"ARCHIVE_BLOCK_DEVICE=/dev/rc-block-home",
			"ARCHIVE_SNAPSHOT_ID=20261214T120000Z",
			"ARCHIVE_ENDPOINT_URL=http://s3.example.com:9000",
			"ARCHIVE_DISABLE_TLS=true",
			"ARCHIVE_TERMINATION_LOG="+termLog,
		)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "block_push.sh output: %s", string(out))

		uploaded, err := os.ReadFile(s3Out)
		require.NoError(t, err)
		assert.Equal(t, "PARTCLONE-EXT4-PAYLOAD", string(uploaded))

		awsArgs, err := os.ReadFile(awsArgsFile)
		require.NoError(t, err)
		assert.Contains(t, string(awsArgs), "s3 cp - s3://example-bucket/cluster/ns/ws/ext4-block/20261214T120000Z.pcl.zst")
		assert.Contains(t, string(awsArgs), "--endpoint-url http://s3.example.com:9000")
		assert.Contains(t, string(awsArgs), "--no-verify-ssl")

		termData, err := os.ReadFile(termLog)
		require.NoError(t, err)
		assert.Equal(t, "ext4-block:20261214T120000Z", string(termData))
	})

	t.Run("push fails when fsck exit code is at least 4", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		binDir := filepath.Join(tmpDir, "bin")
		require.NoError(t, os.MkdirAll(binDir, 0o755))

		termLog := filepath.Join(tmpDir, "termination-log")

		writeStub(t, binDir, "e2fsck", "exit 4")
		writeStub(t, binDir, "partclone.ext4", "exit 0")
		writeStub(t, binDir, "zstd", "cat")
		writeStub(t, binDir, "aws", "cat >/dev/null")

		cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", blockPushScript)

		cmd.Env = append(os.Environ(),
			"PATH="+binDir+":"+os.Getenv("PATH"),
			"ARCHIVE_BUCKET=example-bucket",
			"ARCHIVE_REGION=us-east-2",
			"ARCHIVE_PREFIX=cluster/ns/ws",
			"ARCHIVE_SNAPSHOT_ID=20261214T120000Z",
			"ARCHIVE_TERMINATION_LOG="+termLog,
		)
		require.Error(t, cmd.Run())

		_, statErr := os.Stat(termLog)
		assert.True(t, os.IsNotExist(statErr), "termination log must not be written on e2fsck failure")
	})

	t.Run("push fails when partclone fails mid-pipeline", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		binDir := filepath.Join(tmpDir, "bin")
		require.NoError(t, os.MkdirAll(binDir, 0o755))

		termLog := filepath.Join(tmpDir, "termination-log")

		writeStub(t, binDir, "e2fsck", "exit 0")
		writeStub(t, binDir, "partclone.ext4", "exit 1")
		writeStub(t, binDir, "zstd", "cat")
		writeStub(t, binDir, "aws", "cat >/dev/null")

		cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", blockPushScript)

		cmd.Env = append(os.Environ(),
			"PATH="+binDir+":"+os.Getenv("PATH"),
			"ARCHIVE_BUCKET=example-bucket",
			"ARCHIVE_REGION=us-east-2",
			"ARCHIVE_PREFIX=cluster/ns/ws",
			"ARCHIVE_SNAPSHOT_ID=20261214T120000Z",
			"ARCHIVE_TERMINATION_LOG="+termLog,
		)
		require.Error(t, cmd.Run())

		_, statErr := os.Stat(termLog)
		assert.True(t, os.IsNotExist(statErr), "termination log must not be written when partclone fails")
	})

	t.Run("restore succeeds and detects pipeline failure", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		binDir := filepath.Join(tmpDir, "bin")
		require.NoError(t, os.MkdirAll(binDir, 0o755))

		restoredOut := filepath.Join(tmpDir, "restored.img")
		awsArgsFile := filepath.Join(tmpDir, "aws-restore.args")

		writeStub(t, binDir, "aws", fmt.Sprintf(`printf '%%s\n' "$*" > %q; printf 'RESTORED-BLOCK-DATA'`, awsArgsFile))
		writeStub(t, binDir, "zstd", "cat")
		writeStub(t, binDir, "partclone.ext4", fmt.Sprintf(`cat > %q`, restoredOut))

		cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", blockRestoreScript)

		cmd.Env = append(os.Environ(),
			"PATH="+binDir+":"+os.Getenv("PATH"),
			"ARCHIVE_BUCKET=example-bucket",
			"ARCHIVE_REGION=us-east-2",
			"ARCHIVE_PREFIX=cluster/ns/ws",
			"ARCHIVE_BLOCK_DEVICE=/dev/rc-block-home",
			"ARCHIVE_SNAPSHOT_ID=ext4-block:20261214T120000Z",
			"ARCHIVE_ENDPOINT_URL=https://s3.example.com",
		)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "block_restore.sh output: %s", string(out))

		restored, err := os.ReadFile(restoredOut)
		require.NoError(t, err)
		assert.Equal(t, "RESTORED-BLOCK-DATA", string(restored))

		awsArgs, err := os.ReadFile(awsArgsFile)
		require.NoError(t, err)
		assert.Contains(t, string(awsArgs), "s3 cp s3://example-bucket/cluster/ns/ws/ext4-block/20261214T120000Z.pcl.zst -")
		assert.Contains(t, string(awsArgs), "--endpoint-url https://s3.example.com")

		writeStub(t, binDir, "aws", "exit 1")
		failCmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", blockRestoreScript)
		failCmd.Env = cmd.Env
		require.Error(t, failCmd.Run())
	})
}
