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

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRevalidateMount(t *testing.T) {
	t.Parallel()

	t.Run("rejects a relative path", func(t *testing.T) {
		t.Parallel()

		require.Error(t, revalidateMount(new(bytes.Buffer), "workspace/repo"))
	})

	t.Run("reads an existing directory", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "file"), nil, 0o600))

		var logs bytes.Buffer
		require.NoError(t, revalidateMount(&logs, dir))
		assert.Empty(t, logs.String())
	})

	t.Run("ignores a missing path", func(t *testing.T) {
		t.Parallel()

		var logs bytes.Buffer
		require.NoError(t, revalidateMount(&logs, filepath.Join(t.TempDir(), "gone")))
		assert.Contains(t, logs.String(), "Could not look up")
	})

	t.Run("does not follow a symlink", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		link := filepath.Join(dir, "link")
		require.NoError(t, os.Symlink(filepath.Join(dir, "missing"), link))

		var logs bytes.Buffer
		require.NoError(t, revalidateMount(&logs, link))
		assert.Empty(t, logs.String())
	})

	t.Run("requires the path flag", func(t *testing.T) {
		t.Parallel()

		command := NewCommand()
		command.SetArgs([]string{"revalidate-mount"})
		command.SetOut(new(bytes.Buffer))
		command.SetErr(new(bytes.Buffer))
		require.Error(t, command.Execute())
	})
}
