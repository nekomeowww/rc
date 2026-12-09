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

package rckube

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/fspath"
	rcnative "github.com/nekomeowww/rc/internal/runtime/native"
	"github.com/nekomeowww/rc/pkg/filecopy"
)

type countingReader struct {
	reader io.Reader
	read   int
}

func (counting *countingReader) Read(data []byte) (int, error) {
	count, err := counting.reader.Read(data)
	counting.read += count

	return count, err
}

func TestCopyToDrainsInputWhenUnpackFails(t *testing.T) {
	t.Parallel()
	source := filepath.Join(t.TempDir(), "payload")
	require.NoError(t, os.WriteFile(source, bytes.Repeat([]byte("x"), 1<<20), 0o644))

	stream := new(bytes.Buffer)
	require.NoError(t, filecopy.Pack(stream, source))
	total := stream.Len()
	input := &countingReader{reader: stream}

	command := newCopyToCommand()
	command.SetIn(input)
	command.SetArgs([]string{filepath.Join(t.TempDir(), "missing-parent", "payload")})
	command.SilenceUsage, command.SilenceErrors = true, true
	require.Error(t, command.Execute(), "report the destination error")
	require.Equal(t, total, input.read, "consume the whole stream so the sender can finish")
}

func TestResolveCopyPath(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	native := rcnative.Runtime{
		Home:      filepath.Join(root, "home", "agent"),
		Workspace: filepath.Join(root, "workspace"),
	}

	t.Run("resolves relative paths under the workspace directory", func(t *testing.T) {
		t.Parallel()

		got, err := resolveCopyPath(native, "artifacts/out.txt")
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(native.Workspace, "artifacts", "out.txt"), got)
	})

	t.Run("keeps OS absolute paths unchanged", func(t *testing.T) {
		t.Parallel()

		want := filepath.Join(root, "other", "file.txt")
		got, err := resolveCopyPath(native, want)
		require.NoError(t, err)
		assert.Equal(t, want, got)
	})

	t.Run("localizes container slash paths without duplicating workspace", func(t *testing.T) {
		t.Parallel()

		volRoot := filepath.VolumeName(native.Workspace) + string(filepath.Separator)

		cases := []struct {
			input string
			want  string
		}{
			{
				input: "/workspace",
				want:  native.Workspace,
			},
			{
				input: "/workspace/x",
				want:  filepath.Join(native.Workspace, "x"),
			},
			{
				input: "/home/agent/out",
				want:  filepath.Join(native.Home, "out"),
			},
			{
				input: "/workspace2/x",
				want:  filepath.Join(volRoot, "workspace2", "x"),
			},
		}
		for _, tc := range cases {
			got, err := localizeContainerPath(native, fspath.MustNewAbs(tc.input))
			require.NoError(t, err, "input %q", tc.input)
			assert.Equal(t, tc.want, got, "input %q", tc.input)
		}
	})

	t.Run("resolves /workspace/x against an injected runtime without duplicating workspace", func(t *testing.T) {
		t.Parallel()

		got, err := resolveCopyPath(native, "/workspace/x")
		require.NoError(t, err)

		if filepath.IsAbs("/workspace/x") {
			assert.Equal(t, "/workspace/x", got)
		} else {
			assert.Equal(t, filepath.Join(native.Workspace, "x"), got)
		}

		assert.NotEqual(t, filepath.Join(native.Workspace, "workspace", "x"), got)
	})
}
