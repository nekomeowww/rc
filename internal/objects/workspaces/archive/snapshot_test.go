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

package archive

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSnapshotIDClassificationAndParsing(t *testing.T) {
	t.Parallel()

	t.Run("classifies Kopia, ext4-block, and VolumeSnapshot identifiers", func(t *testing.T) {
		t.Parallel()

		kopia := SnapshotID("k1234567890abcdef")
		assert.Equal(t, SnapshotKindKopia, kopia.Kind())
		assert.False(t, kopia.IsExt4Block())
		assert.False(t, kopia.IsVolumeSnapshot())
		assert.False(t, kopia.UseExt4BlockRestore(true))

		block := NewExt4BlockSnapshotID("2026-12-18_01")
		assert.Equal(t, Ext4BlockSnapshotPrefix+"2026-12-18_01", block.String())
		assert.Equal(t, SnapshotKindExt4Block, block.Kind())
		assert.True(t, block.IsExt4Block())
		assert.False(t, block.IsVolumeSnapshot())
		assert.True(t, block.UseExt4BlockRestore(true))
		assert.False(t, block.UseExt4BlockRestore(false))

		volSnap := NewVolumeSnapshotID("ws-snap-1")
		assert.Equal(t, VolumeSnapshotPrefix+"ws-snap-1", volSnap.String())
		assert.Equal(t, SnapshotKindVolumeSnapshot, volSnap.Kind())
		assert.True(t, volSnap.IsVolumeSnapshot())
		assert.False(t, volSnap.IsExt4Block())

		name, ok := volSnap.VolumeSnapshotName()
		assert.True(t, ok)
		assert.Equal(t, "ws-snap-1", name)

		_, ok = SnapshotID(VolumeSnapshotPrefix + "   ").VolumeSnapshotName()
		assert.False(t, ok)

		_, ok = kopia.VolumeSnapshotName()
		assert.False(t, ok)
	})

	t.Run("validates and parses S3 snapshot IDs", func(t *testing.T) {
		t.Parallel()

		validID, ok := ParseS3SnapshotID("  k1234567890abcdef\n")
		assert.True(t, ok)
		assert.Equal(t, SnapshotID("k1234567890abcdef"), validID)

		blockID, ok := ParseS3SnapshotID(Ext4BlockSnapshotPrefix + "2026-12-18_01")
		assert.True(t, ok)
		assert.Equal(t, NewExt4BlockSnapshotID("2026-12-18_01"), blockID)

		invalid := []string{
			"",
			Ext4BlockSnapshotPrefix,
			VolumeSnapshotPrefix + "ws-snap-1",
			"bad snapshot id",
			"secret=value",
			strings.Repeat("a", maxSnapshotIDLength+1),
		}
		for _, candidate := range invalid {
			_, ok := ParseS3SnapshotID(candidate)
			assert.False(t, ok, "expected %q to be rejected", candidate)
		}
	})
}
