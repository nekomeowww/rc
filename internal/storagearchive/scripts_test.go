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

// ROOT CAUSE:
//
// When a Kopia restore-home container is interrupted mid-restore (for example by
// OOMKill, Spot preemption, or a transient S3 error) after writing read-only
// files such as git packfiles (0444) or Go module cache directories (0555), the
// home PVC retains those partial entries without writing $ARCHIVE_RESTORE_MARKER.
// On retry, kopia snapshot restore runs as the non-root Workspace UID and opens
// existing 0444 files with O_WRONLY|O_TRUNC, failing permanently with EACCES
// ("permission denied") in an Init:CrashLoopBackOff loop.
//
// The fix cleans leftover partial entries under $ARCHIVE_HOME_DIR (after
// connecting to S3 and confirming a non-empty snapshot ID, while preserving
// ext4's lost+found directory and making read-only subdirectories writable
// before removal) right before running kopia snapshot restore.
func TestKopiaRestoreScript(t *testing.T) {
	t.Parallel()

	if goruntime.GOOS == string(corev1.Windows) {
		t.Skip("POSIX /bin/sh archive script runs in Linux containers only")
	}

	runRestoreScript := func(t *testing.T, homeDir, markerPath, snapID, stubBody string) (string, string, error) {
		t.Helper()

		binDir := t.TempDir()
		logFile := filepath.Join(binDir, "kopia.log")
		stubPath := filepath.Join(binDir, "kopia")
		stubScript := "#!/bin/sh\nset -eu\nprintf '%s\\n' \"$*\" >> " + fmt.Sprintf("%q", logFile) + "\n" + stubBody + "\n"
		require.NoError(t, os.WriteFile(stubPath, []byte(stubScript), 0o755))

		cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", restoreCommand())
		cmd.Env = []string{
			"PATH=" + binDir + ":" + os.Getenv("PATH"),
			"ARCHIVE_BUCKET=test-bucket",
			"ARCHIVE_REGION=us-east-2",
			"ARCHIVE_PREFIX=cluster/ns/ws/",
			"ARCHIVE_HOME_DIR=" + homeDir,
			"ARCHIVE_RESTORE_MARKER=" + markerPath,
			"ARCHIVE_SNAPSHOT_ID=" + snapID,
		}

		out, err := cmd.CombinedOutput()
		logBytes, _ := os.ReadFile(logFile)

		return string(out), string(logBytes), err
	}

	t.Run("cleans partial read-only files and directories before retrying restore", func(t *testing.T) {
		t.Parallel()

		homeDir := t.TempDir()
		markerPath := filepath.Join(homeDir, ".rc-restored")

		// Simulate ext4 lost+found plus partial read-only artifacts left by an
		// interrupted Kopia restore (0444 git packfile, 0555 Go module cache
		// directories, dangling symlink, and a stale temp file).
		lostAndFound := filepath.Join(homeDir, "lost+found")
		require.NoError(t, os.Mkdir(lostAndFound, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(lostAndFound, "sentinel"), []byte("keep"), 0o600))

		packDir := filepath.Join(homeDir, ".git", "objects", "pack")
		packFile := filepath.Join(packDir, "pack-32d62d.pack")
		require.NoError(t, os.MkdirAll(packDir, 0o755))
		require.NoError(t, os.WriteFile(packFile, []byte("partial-pack"), 0o444))

		modDir := filepath.Join(homeDir, "go", "pkg", "mod", "example.com@v1.0.0")
		modSubDir := filepath.Join(modDir, "sub")
		modFile := filepath.Join(modSubDir, "mod.go")
		require.NoError(t, os.MkdirAll(modSubDir, 0o755))
		require.NoError(t, os.WriteFile(modFile, []byte("partial-mod"), 0o444))
		require.NoError(t, os.Chmod(modSubDir, 0o555))
		require.NoError(t, os.Chmod(modDir, 0o555))

		// Restore write bits in cleanup so Go's t.TempDir() removal always succeeds
		// even when the test fails before the fix is applied.
		t.Cleanup(func() {
			_ = os.Chmod(modDir, 0o755)
			_ = os.Chmod(modSubDir, 0o755)
			_ = os.Chmod(packFile, 0o644)
			_ = os.Chmod(modFile, 0o644)
		})

		require.NoError(t, os.Symlink("/nonexistent/target", filepath.Join(homeDir, "dangling-link")))
		require.NoError(t, os.WriteFile(filepath.Join(homeDir, "stale.tmp"), []byte("stale"), 0o644))

		// Simulate real `kopia snapshot restore` behavior: creating/overwriting
		// restored files directly without unlinking existing 0444 entries first.
		kopiaStub := `
if [ "$1" = "snapshot" ] && [ "$2" = "restore" ]; then
  mkdir -p "$ARCHIVE_HOME_DIR/.git/objects/pack" "$ARCHIVE_HOME_DIR/go/pkg/mod/example.com@v1.0.0/sub"
  printf 'fresh-pack' > "$ARCHIVE_HOME_DIR/.git/objects/pack/pack-32d62d.pack"
  printf 'fresh-mod' > "$ARCHIVE_HOME_DIR/go/pkg/mod/example.com@v1.0.0/sub/mod.go"
  chmod 0444 "$ARCHIVE_HOME_DIR/.git/objects/pack/pack-32d62d.pack" "$ARCHIVE_HOME_DIR/go/pkg/mod/example.com@v1.0.0/sub/mod.go"
  chmod 0555 "$ARCHIVE_HOME_DIR/go/pkg/mod/example.com@v1.0.0/sub" "$ARCHIVE_HOME_DIR/go/pkg/mod/example.com@v1.0.0"
fi
`

		out, kopiaLog, err := runRestoreScript(t, homeDir, markerPath, "snap-123", kopiaStub)
		require.NoError(t, err, "restore retry should succeed; output: %s", out)
		assert.Contains(t, kopiaLog, "snapshot restore")

		packData, err := os.ReadFile(packFile)
		require.NoError(t, err)
		assert.Equal(t, "fresh-pack", string(packData))

		modData, err := os.ReadFile(modFile)
		require.NoError(t, err)
		assert.Equal(t, "fresh-mod", string(modData))

		_, err = os.Stat(filepath.Join(homeDir, "stale.tmp"))
		assert.True(t, os.IsNotExist(err), "stale partial file should be removed before restore")

		_, err = os.Lstat(filepath.Join(homeDir, "dangling-link"))
		assert.True(t, os.IsNotExist(err), "stale dangling symlink should be removed before restore")

		sentinel, err := os.ReadFile(filepath.Join(lostAndFound, "sentinel"))
		require.NoError(t, err)
		assert.Equal(t, "keep", string(sentinel), "ext4 lost+found must be preserved")

		_, err = os.Stat(markerPath)
		require.NoError(t, err, "restore marker should be written after restore succeeds")
	})

	t.Run("skips cleanup and restore when restore marker already exists", func(t *testing.T) {
		t.Parallel()

		homeDir := t.TempDir()
		markerPath := filepath.Join(homeDir, ".rc-restored")
		userFile := filepath.Join(homeDir, "user-work.txt")

		require.NoError(t, os.WriteFile(markerPath, nil, 0o644))
		require.NoError(t, os.WriteFile(userFile, []byte("precious"), 0o644))

		_, kopiaLog, err := runRestoreScript(t, homeDir, markerPath, "snap-123", "")
		require.NoError(t, err)
		assert.Empty(t, kopiaLog, "must not invoke kopia when marker already exists")

		got, err := os.ReadFile(userFile)
		require.NoError(t, err)
		assert.Equal(t, "precious", string(got))
	})

	t.Run("does not clean home directory when repository connect fails", func(t *testing.T) {
		t.Parallel()

		homeDir := t.TempDir()
		markerPath := filepath.Join(homeDir, ".rc-restored")
		existingFile := filepath.Join(homeDir, "existing.txt")
		require.NoError(t, os.WriteFile(existingFile, []byte("keep-on-connect-err"), 0o644))

		_, _, err := runRestoreScript(t, homeDir, markerPath, "snap-123", `
if [ "$1" = "repository" ] && [ "$2" = "connect" ]; then
  exit 1
fi
`)
		require.Error(t, err)

		got, err := os.ReadFile(existingFile)
		require.NoError(t, err)
		assert.Equal(t, "keep-on-connect-err", string(got))
	})
}

// TestKopiaRestoreRetryContainer runs the embedded kopia_restore.sh against the
// real DefaultKopiaImage container as non-root uid=1000 with a root-owned 0700
// lost+found directory, proving both that a direct retry fails with EACCES on
// 0444/0555 partial trees and that kopia_restore.sh recovers cleanly.
// Enable with: RC_TEST_KOPIA_DOCKER=1 go test -v -run TestKopiaRestoreRetryContainer ./internal/storagearchive/...
func TestKopiaRestoreRetryContainer(t *testing.T) {
	t.Parallel()

	if os.Getenv("RC_TEST_KOPIA_DOCKER") != "1" {
		t.Skip("set RC_TEST_KOPIA_DOCKER=1 to run the real kopia container retry test")
	}

	_, err := exec.LookPath("docker")
	if err != nil {
		t.Skipf("docker CLI unavailable: %v", err)
	}

	scriptFile := filepath.Join(t.TempDir(), "kopia_restore.sh")
	require.NoError(t, os.WriteFile(scriptFile, []byte(kopiaRestoreScript), 0o644))

	harness := `
set -eu
mkdir -p /tmp/src/.git/objects/pack /tmp/src/go/pkg/mod/example.com@v1.0.0/sub /tmp/repo /tmp/home/lost+found /tmp/kopia /tmp/bin
printf 'pack-bytes' > /tmp/src/.git/objects/pack/pack-test.pack
printf 'package sub\n' > /tmp/src/go/pkg/mod/example.com@v1.0.0/sub/mod.go
printf 'hello\n' > /tmp/src/normal.txt
ln -s normal.txt /tmp/src/link
chmod 0444 /tmp/src/.git/objects/pack/pack-test.pack /tmp/src/go/pkg/mod/example.com@v1.0.0/sub/mod.go
chmod 0555 /tmp/src/go/pkg/mod/example.com@v1.0.0/sub /tmp/src/go/pkg/mod/example.com@v1.0.0
printf 'root-sentinel' > /tmp/home/lost+found/sentinel
chmod 0700 /tmp/home/lost+found
chown -R 1000:1000 /tmp/repo /tmp/kopia /tmp/home
chown -R 0:0 /tmp/home/lost+found

cat > /tmp/bin/kopia << 'EOF'
#!/bin/sh
if [ "$1" = "repository" ] && [ "$2" = "connect" ] && [ "$3" = "s3" ]; then
  exec /bin/kopia repository connect filesystem --path=/tmp/repo --disable-file-logging --no-check-for-updates
fi
exec /bin/kopia "$@"
EOF
chmod 0755 /tmp/bin/kopia

setpriv --reuid=1000 --regid=1000 --clear-groups /bin/sh -eu -c '
export PATH=/tmp/bin:$PATH
export KOPIA_PASSWORD=test KOPIA_CONFIG_PATH=/tmp/kopia/repo.config KOPIA_CACHE_DIRECTORY=/tmp/kopia/cache KOPIA_LOG_DIR=/tmp/kopia/logs
export ARCHIVE_HOME_DIR=/tmp/home ARCHIVE_RESTORE_MARKER=/tmp/home/.rc-restored

/bin/kopia repository create filesystem --path=/tmp/repo --disable-file-logging --no-check-for-updates
SNAP_ID=$(/bin/kopia snapshot create /tmp/src --json --disable-file-logging | sed -n "s/.*\"id\"[[:space:]]*:[[:space:]]*\"\([^\"]*\)\".*/\1/p" | head -n 1)
export ARCHIVE_SNAPSHOT_ID="$SNAP_ID"

# Attempt 1: simulate an interrupted restore that populated read-only entries without writing the marker.
/bin/kopia snapshot restore --disable-file-logging --skip-owners --parallel=4 "$SNAP_ID" /tmp/home
ln -s /nonexistent /tmp/home/dangling-link

# Confirm raw retry reproduces EACCES on 0444/0555 entries.
if /bin/kopia snapshot restore --disable-file-logging --skip-owners --parallel=4 "$SNAP_ID" /tmp/home; then
  echo "expected direct retry to fail with permission denied" >&2
  exit 1
fi

# Attempt 2: embedded kopia_restore.sh must clean partial state and succeed.
sh -eu /scripts/kopia_restore.sh

test "$(cat /tmp/home/.git/objects/pack/pack-test.pack)" = "pack-bytes"
test "$(cat /tmp/home/go/pkg/mod/example.com@v1.0.0/sub/mod.go)" = "package sub"
test -f /tmp/home/.rc-restored
test ! -L /tmp/home/dangling-link
'

test "$(cat /tmp/home/lost+found/sentinel)" = "root-sentinel"
`

	cmd := exec.CommandContext(t.Context(),
		"docker", "run", "--rm",
		"-v", scriptFile+":/scripts/kopia_restore.sh:ro",
		"--entrypoint", "/bin/sh",
		DefaultKopiaImage,
		"-eu", "-c", harness,
	)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "real kopia container retry test failed:\n%s", string(out))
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
