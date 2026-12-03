//go:build unix

package cli

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestPublishStageRunFile(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// publish read output/run.json with os.Stat and os.ReadFile, which follow
	// symlinks and open FIFOs and devices. The root run stage owns output/,
	// so it could make run.json a FIFO and hang publish, or point it at a
	// file it does not own.
	//
	// publish now opens run.json like the layers: through os.Root, and only
	// as a regular file.
	tests := []struct {
		name  string
		plant func(t *testing.T, runFile string)
	}{
		{
			name: "rejects a symlink",
			plant: func(t *testing.T, runFile string) {
				t.Helper()

				elsewhere := filepath.Join(t.TempDir(), "run.json")
				raw, err := os.ReadFile(runFile)
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(elsewhere, raw, 0o600))
				require.NoError(t, os.Remove(runFile))
				require.NoError(t, os.Symlink(elsewhere, runFile))
			},
		},
		{
			name: "rejects a named pipe",
			plant: func(t *testing.T, runFile string) {
				t.Helper()

				require.NoError(t, os.Remove(runFile))
				require.NoError(t, syscall.Mkfifo(runFile, 0o600))
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			pod := newEnvBuildPod(t)
			require.NoError(t, pod.stage("prepare", testEnvRepoFlag, "--tools-dir="+pod.tools))
			require.NoError(t, pod.stage("run", "--root="+pod.root, "--skip-mounts=false", "--build-secrets-dir="+pod.secrets))
			tt.plant(t, filepath.Join(pod.workDir, "output", "run.json"))

			done := make(chan error, 1)
			go func() {
				done <- pod.stage("publish", testEnvRepoFlag, "--termination-log="+pod.termLog)
			}()
			select {
			case err := <-done:
				require.ErrorContains(t, err, "run.json")
			case <-time.After(10 * time.Second):
				t.Fatal("publish blocked on run.json")
			}
		})
	}
}
