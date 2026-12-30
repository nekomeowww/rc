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

package nodestate

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/nekomeowww/rc/internal/common/hotmount"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testPodUID    = "pod-uid"
	testNamespace = "team"
	testPodName   = "workspace"
	testMountPath = "src"
	testWorktree  = "wt-1"
)

func TestRecordStore(t *testing.T) {
	t.Parallel()

	t.Run("saves, loads, and deletes a record", func(t *testing.T) {
		t.Parallel()

		store, err := NewRecordStore(t.TempDir())
		require.NoError(t, err)

		record := NewPodRecord(testPodUID, testNamespace, testPodName)
		record.Attachments[AttachmentKey(hotmount.RoleWorkspace, testMountPath)] = &Attachment{
			Role:      hotmount.RoleWorkspace,
			Rel:       testMountPath,
			BusTarget: "/kubelet/pods/pod-uid/volumes/kubernetes.io~csi/hot-worktrees/mount",
			ClaimName: "claim-1",
			Device:    42,
			HasDevice: true,
			Users:     []string{"sig"},
			State:     StateAttached,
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

		stateDir := t.TempDir()
		store, err := NewRecordStore(stateDir)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(stateDir, recordsDir, "broken.json"), []byte("{"), 0o600))

		_, err = store.Load()
		require.Error(t, err)
	})

	t.Run("skips the temporary file of an interrupted save", func(t *testing.T) {
		t.Parallel()

		stateDir := t.TempDir()
		store, err := NewRecordStore(stateDir)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(stateDir, recordsDir, "."+testPodUID+"-123"), []byte("{"), 0o600))

		loaded, err := store.Load()
		require.NoError(t, err)
		assert.Empty(t, loaded)
	})
}

func TestAttachmentContainerPath(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "/workspace/src", (&Attachment{Role: hotmount.RoleWorkspace, Rel: testMountPath}).ContainerPath())
	assert.Equal(t, "/mnt/rc/worktrees/wt-1", (&Attachment{Role: hotmount.RoleRoots, Rel: testWorktree}).ContainerPath())
}

func TestVolumeStore(t *testing.T) {
	t.Parallel()

	t.Run("saves, loads, and deletes a volume", func(t *testing.T) {
		t.Parallel()

		store, err := NewVolumeStore(t.TempDir())
		require.NoError(t, err)

		volume := PublishedVolume{PodUID: testPodUID, Role: hotmount.RoleWorkspace}
		require.NoError(t, store.Save("csi-0123", volume))

		loaded, found, err := store.Load("csi-0123")
		require.NoError(t, err)
		assert.True(t, found)
		assert.Equal(t, volume, loaded)

		require.NoError(t, store.Delete("csi-0123"))
		require.NoError(t, store.Delete("csi-0123"), "deleting a missing volume succeeds")

		_, found, err = store.Load("csi-0123")
		require.NoError(t, err)
		assert.False(t, found)
	})

	t.Run("rejects a record that leaves the bus directories", func(t *testing.T) {
		t.Parallel()

		store, err := NewVolumeStore(t.TempDir())
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(store.Path("csi-0123"), []byte(`{"podUID":"..","role":"workspace"}`), 0o600))

		_, _, err = store.Load("csi-0123")
		require.Error(t, err)
	})
}
