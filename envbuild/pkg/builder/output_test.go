package builder

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOpenOutputFileReadsRegularFiles(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, envLayerFile), []byte("layer"), 0o644))

	f, err := openOutputFile(dir, envLayerFile)
	require.NoError(t, err)
	defer func() {
		_ = f.Close()
	}()
	body, err := io.ReadAll(f)
	require.NoError(t, err)
	assert.Equal(t, "layer", string(body))
}

func TestOpenOutputFileRejectsWhatTheRunStageCouldPlant(t *testing.T) {
	t.Parallel()

	outside := filepath.Join(t.TempDir(), "config.json")
	require.NoError(t, os.WriteFile(outside, []byte("credential"), 0o600))

	cases := map[string]func(t *testing.T, path string){
		"symlink out of the dir": func(t *testing.T, path string) {
			require.NoError(t, os.Symlink(outside, path))
		},
		"symlink within the dir": func(t *testing.T, path string) {
			other := filepath.Join(filepath.Dir(path), "other")
			require.NoError(t, os.WriteFile(other, []byte("x"), 0o644))
			require.NoError(t, os.Symlink(other, path))
		},
		"directory": func(t *testing.T, path string) {
			require.NoError(t, os.Mkdir(path, 0o755))
		},
		"named pipe": func(t *testing.T, path string) {
			require.NoError(t, syscall.Mkfifo(path, 0o644))
		},
	}
	for name, plant := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			plant(t, filepath.Join(dir, envLayerFile))

			_, err := openOutputFile(dir, envLayerFile)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "not a regular file")
		})
	}
}

func TestRunSetupWritesOnlyToTheOutputDir(t *testing.T) {
	t.Parallel()

	builder, _, _, opts := newInPlaceTest(t, "")
	prepared, err := builder.Prepare(t.Context(), opts)
	require.NoError(t, err)
	before, err := os.ReadDir(opts.PreparedDir)
	require.NoError(t, err)

	_, err = RunSetup(t.Context(), opts, prepared)
	require.NoError(t, err)

	after, err := os.ReadDir(opts.PreparedDir)
	require.NoError(t, err)
	assert.Equal(t, len(before), len(after), "the run stage must not write the prepared dir")
	assert.FileExists(t, filepath.Join(opts.OutputDir, envLayerFile))
}

func TestRedactorCatchesSecretsSplitAcrossWrites(t *testing.T) {
	t.Parallel()

	var out strings.Builder
	r := newRedactor(&out, map[string][]byte{
		"token": []byte("s3cr3t-value"),
		"key":   []byte("-----BEGIN KEY-----\nabcdefgh\n-----END KEY-----\n"),
	})
	for _, chunk := range []string{
		"token=s3cr",
		"3t-value ok\n",
		"-----BEGIN KEY-----\nabcdefgh\n",
		"tail without newline s3cr3t-value",
	} {
		_, err := r.Write([]byte(chunk))
		require.NoError(t, err)
	}
	require.NoError(t, r.Flush())

	assert.Equal(t, "token=*** ok\n***\n***\ntail without newline ***", out.String())
}
