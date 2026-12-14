package blockdev

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseMountInfoExt4(t *testing.T) {
	t.Parallel()

	sample := `27 1 0:24 / / rw,relatime shared:1 - virtiofs none rw
102 27 0:45 / /var/lib/docker rw,relatime - virtiofs none rw
105 27 253:1 / /home/agent rw,relatime shared:12 - ext4 /dev/rc-block-home rw,stripe=2048
`

	assert.True(t, parseMountInfoExt4(sample, "/home/agent"))
	assert.True(t, parseMountInfoExt4(sample, "/home/agent/"))
	assert.False(t, parseMountInfoExt4(sample, "/var/lib/docker"), "virtiofs pre-mount must not be treated as ext4")
	assert.False(t, parseMountInfoExt4(sample, "/mnt/other"))
}

func TestParseWipefsSignatures(t *testing.T) {
	t.Parallel()

	assert.Empty(t, parseWipefsSignatures("\n  \n"))
	assert.Equal(t, "gpt", parseWipefsSignatures("gpt\n"))
	assert.Equal(t, "dos,LVM2_member", parseWipefsSignatures("  dos \nLVM2_member\n"))
}

func TestPrepareExt4RejectsEmptyPaths(t *testing.T) {
	t.Parallel()

	err := PrepareExt4(context.Background(), Ext4Options{})
	require.Error(t, err)
	require.EqualError(t, err, "device path and mount path must be set")
}

func TestParseExt4SuperblockSizeBytes(t *testing.T) {
	t.Parallel()

	t.Run("Valid32BitSuperblock", func(t *testing.T) {
		t.Parallel()

		sb := make([]byte, ext4SuperblockSize)
		binary.LittleEndian.PutUint16(sb[0x38:0x3A], ext4SuperblockMagic)
		binary.LittleEndian.PutUint32(sb[0x18:0x1C], 2)       // 4096-byte blocks
		binary.LittleEndian.PutUint32(sb[0x04:0x08], 2621440) // 10 GiB

		fsBytes, blockSize, err := parseExt4SuperblockSizeBytes(sb)
		require.NoError(t, err)
		assert.Equal(t, uint64(4096), blockSize)
		assert.Equal(t, uint64(10<<30), fsBytes)
	})

	t.Run("Valid64BitSuperblock", func(t *testing.T) {
		t.Parallel()

		sb := make([]byte, ext4SuperblockSize)
		binary.LittleEndian.PutUint16(sb[0x38:0x3A], ext4SuperblockMagic)
		binary.LittleEndian.PutUint32(sb[0x18:0x1C], 2) // 4096-byte blocks
		binary.LittleEndian.PutUint32(sb[0x60:0x64], ext4FeatureIncompat64Bit)
		binary.LittleEndian.PutUint32(sb[0x04:0x08], 0)
		binary.LittleEndian.PutUint32(sb[0x150:0x154], 1) // 2^32 blocks * 4096 = 16 TiB

		fsBytes, blockSize, err := parseExt4SuperblockSizeBytes(sb)
		require.NoError(t, err)
		assert.Equal(t, uint64(4096), blockSize)
		assert.Equal(t, uint64(1<<32)*4096, fsBytes)
	})

	t.Run("InvalidMagic", func(t *testing.T) {
		t.Parallel()

		sb := make([]byte, ext4SuperblockSize)
		_, _, err := parseExt4SuperblockSizeBytes(sb)
		require.Error(t, err)
	})

	t.Run("ReadsFromImageFileOffset1024", func(t *testing.T) {
		t.Parallel()

		imgPath := filepath.Join(t.TempDir(), "disk.img")
		buf := make([]byte, ext4SuperblockOffset+ext4SuperblockSize)
		sb := buf[ext4SuperblockOffset:]
		binary.LittleEndian.PutUint16(sb[0x38:0x3A], ext4SuperblockMagic)
		binary.LittleEndian.PutUint32(sb[0x18:0x1C], 2)
		binary.LittleEndian.PutUint32(sb[0x04:0x08], 1310720) // 5 GiB
		require.NoError(t, os.WriteFile(imgPath, buf, 0o600))

		fsBytes, blockSize, err := readExt4SuperblockSizeBytes(imgPath)
		require.NoError(t, err)
		assert.Equal(t, uint64(4096), blockSize)
		assert.Equal(t, uint64(5<<30), fsBytes)
	})
}

func TestDeviceExceedsFilesystem(t *testing.T) {
	t.Parallel()

	const gib = uint64(1 << 30)

	assert.False(t, deviceExceedsFilesystem(10*gib, 10*gib, 4096), "exact match skips resize2fs")
	assert.False(t, deviceExceedsFilesystem(10*gib+2<<20, 10*gib, 4096), "within 4 MiB alignment slack skips resize2fs")
	assert.False(t, deviceExceedsFilesystem(9*gib, 10*gib, 4096), "smaller device skips resize2fs")
	assert.True(t, deviceExceedsFilesystem(11*gib, 10*gib, 4096), "expanded PVC runs resize2fs")
}
