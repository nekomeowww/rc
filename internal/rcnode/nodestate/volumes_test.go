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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/internal/common/hotmount"
)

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
