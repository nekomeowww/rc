//go:build unix

package builder

import (
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOpenOutputFile(t *testing.T) {
	t.Parallel()

	t.Run("reads a regular file", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, envLayerFile), []byte("layer"), 0o644))

		f, err := OpenOutputFile(dir, envLayerFile)
		require.NoError(t, err)

		defer func() {
			_ = f.Close()
		}()

		body, err := io.ReadAll(f)
		require.NoError(t, err)
		assert.Equal(t, "layer", string(body))
	})

	// ROOT CAUSE:
	//
	// publish read the layer at a path the root run stage recorded in
	// run.json and followed a symlinked layer.tar, so user code could make
	// publish push the publish container's registry credential as a layer.
	//
	// publish now opens fixed file names in output/ through os.Root and
	// accepts only regular files.
	t.Run("rejects what the run stage could plant", func(t *testing.T) {
		t.Parallel()

		outside := filepath.Join(t.TempDir(), "config.json")
		require.NoError(t, os.WriteFile(outside, []byte("credential"), 0o600))

		cases := map[string]func(t *testing.T, path string){
			"symlink out of the dir": func(t *testing.T, path string) {
				t.Helper()
				require.NoError(t, os.Symlink(outside, path))
			},
			"symlink within the dir": func(t *testing.T, path string) {
				t.Helper()

				other := filepath.Join(filepath.Dir(path), "other")
				require.NoError(t, os.WriteFile(other, []byte("x"), 0o644))
				require.NoError(t, os.Symlink(other, path))
			},
			"directory": func(t *testing.T, path string) {
				t.Helper()
				require.NoError(t, os.Mkdir(path, 0o755))
			},
			"named pipe": func(t *testing.T, path string) {
				t.Helper()
				require.NoError(t, syscall.Mkfifo(path, 0o644))
			},
		}
		for name, plant := range cases {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				dir := t.TempDir()
				plant(t, filepath.Join(dir, envLayerFile))

				_, err := OpenOutputFile(dir, envLayerFile)
				require.Error(t, err)
				assert.Contains(t, err.Error(), "not a regular file")
			})
		}
	})
}

func TestRun(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// The run stage, which executes user code as root, shared one writable
	// work dir with prepare and publish and could rewrite prepare.json to
	// change where publish pushes.
	//
	// prepare now writes prepared/, mounted read-only in the run stage, and
	// the run stage writes only output/.
	t.Run("writes only to the output dir", func(t *testing.T) {
		t.Parallel()

		readDirContents := func(dir string) map[string][]byte {
			entries, readErr := os.ReadDir(dir)
			require.NoError(t, readErr)

			contents := make(map[string][]byte, len(entries))

			for _, entry := range entries {
				if entry.IsDir() {
					continue
				}

				data, fileErr := os.ReadFile(filepath.Join(dir, entry.Name()))
				require.NoError(t, fileErr)

				contents[entry.Name()] = data
			}

			return contents
		}

		builder, _, _, opts := newInPlaceTest(t, "")
		prepared, err := builder.Prepare(t.Context(), opts)
		require.NoError(t, err)

		before := readDirContents(opts.PreparedDir)

		_, err = builder.Run(t.Context(), opts, prepared)
		require.NoError(t, err)

		after := readDirContents(opts.PreparedDir)
		assert.Equal(t, before, after, "the run stage must not modify the prepared dir")
		assert.FileExists(t, filepath.Join(opts.OutputDir, envLayerFile))
	})
}
