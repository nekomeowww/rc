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

package rcnode

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/internal/common/hotmount"
)

func TestRecordStore(t *testing.T) {
	t.Parallel()

	t.Run("saves, loads, and deletes a record", func(t *testing.T) {
		t.Parallel()

		store, err := newRecordStore(filepath.Join(t.TempDir(), recordsDir))
		require.NoError(t, err)

		record := newPodRecord(testPodUID, testNamespace, testPodName)
		record.Attachments[attachmentKey(hotmount.RoleWorkspace, testMountPath)] = &attachment{
			Role:      hotmount.RoleWorkspace,
			Rel:       testMountPath,
			BusTarget: testWorkspaceBus,
			ClaimName: testClaim,
			Device:    testDevice,
			HasDevice: true,
			Users:     []string{"sig"},
			State:     stateAttached,
		}
		require.NoError(t, store.Save(record))

		loaded, err := store.Load()
		require.NoError(t, err)
		assert.Equal(t, record, loaded[testPodUID])

		clear(record.Attachments)
		require.NoError(t, store.Save(record), "a record without attachments is deleted")

		loaded, err = store.Load()
		require.NoError(t, err)
		assert.Empty(t, loaded)
	})

	t.Run("fails on a record it cannot decode", func(t *testing.T) {
		t.Parallel()

		dir := filepath.Join(t.TempDir(), recordsDir)
		store, err := newRecordStore(dir)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "broken.json"), []byte("{"), 0o600))

		_, err = store.Load()
		require.Error(t, err)
	})
}

func TestAttachmentContainerPath(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "/workspace/src", (&attachment{Role: hotmount.RoleWorkspace, Rel: testMountPath}).containerPath())
	assert.Equal(t, "/mnt/rc/worktrees/wt-1", (&attachment{Role: hotmount.RoleRoots, Rel: testWorktree}).containerPath())
}
