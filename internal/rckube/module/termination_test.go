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

package module

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTerminationWriter(t *testing.T) {
	t.Parallel()

	t.Run("does not create a missing file", func(t *testing.T) {
		t.Parallel()

		path := filepath.Join(t.TempDir(), "termination-log")
		writer := newTerminationWriter(path)

		require.NoError(t, writer.write([]byte(`{"v":1}`)))
		assert.NoFileExists(t, path)
	})

	t.Run("replaces the content on every write", func(t *testing.T) {
		t.Parallel()

		path := filepath.Join(t.TempDir(), "termination-log")
		require.NoError(t, os.WriteFile(path, []byte("an older, longer table"), 0o600))

		writer := newTerminationWriter(path)
		require.NoError(t, writer.write([]byte(`{"v":1}`)))

		data, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Equal(t, `{"v":1}`, string(data))
	})
}
