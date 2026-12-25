package blockdev

import (
	"context"
	"os"
	"os/exec"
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

func TestFormatExt4(t *testing.T) {
	t.Parallel()

	t.Run("rejects empty device path", func(t *testing.T) {
		t.Parallel()

		err := FormatExt4(context.Background(), "")
		require.Error(t, err)
		require.EqualError(t, err, "device path must be set")
	})

	t.Run("formats a blank image and is idempotent on subsequent runs", func(t *testing.T) {
		t.Parallel()

		_, lookErr := exec.LookPath("mkfs.ext4")
		if lookErr != nil {
			t.Skip("mkfs.ext4 not available in PATH")
		}

		imgPath := filepath.Join(t.TempDir(), "disk.img")
		f, err := os.Create(imgPath)
		require.NoError(t, err)
		require.NoError(t, f.Truncate(16<<20))
		require.NoError(t, f.Close())

		require.NoError(t, FormatExt4(context.Background(), imgPath))

		info, err := probeBlockDevice(imgPath)
		require.NoError(t, err)
		assert.Equal(t, ext4FSType, info.Name)

		// Second call must hit the fast-path ext4 probe without reformatting.
		require.NoError(t, FormatExt4(context.Background(), imgPath))
	})
}

func TestPrepareExt4RejectsEmptyPaths(t *testing.T) {
	t.Parallel()

	err := PrepareExt4(context.Background(), Ext4Options{})
	require.Error(t, err)
	require.EqualError(t, err, "device path and mount path must be set")
}

func TestExt4NeedsResize(t *testing.T) {
	t.Parallel()

	t.Run("defaults to true when device path cannot be probed", func(t *testing.T) {
		t.Parallel()

		assert.True(t, ext4NeedsResize(filepath.Join(t.TempDir(), "missing.img"), nil))
	})

	t.Run("defaults to true for unformatted image", func(t *testing.T) {
		t.Parallel()

		imgPath := filepath.Join(t.TempDir(), "blank.img")
		require.NoError(t, os.WriteFile(imgPath, make([]byte, 64<<10), 0o600))

		assert.True(t, ext4NeedsResize(imgPath, nil))
	})

	t.Run("detects unchanged and expanded ext4 image", func(t *testing.T) {
		t.Parallel()

		mkfsPath, err := exec.LookPath("mkfs.ext4")
		if err != nil {
			t.Skip("mkfs.ext4 not available in PATH")
		}

		imgPath := filepath.Join(t.TempDir(), "disk.img")
		f, err := os.Create(imgPath)
		require.NoError(t, err)
		require.NoError(t, f.Truncate(16<<20))
		require.NoError(t, f.Close())

		out, err := exec.CommandContext(context.Background(), mkfsPath, "-F", "-q", imgPath).CombinedOutput()
		require.NoError(t, err, "mkfs.ext4 output: %s", string(out))

		info, err := probeBlockDevice(imgPath)
		require.NoError(t, err)
		assert.Equal(t, ext4FSType, info.Name)
		assert.False(t, ext4NeedsResize(imgPath, info), "freshly formatted image matching device size should skip resize2fs")

		require.NoError(t, os.Truncate(imgPath, 32<<20))
		assert.True(t, ext4NeedsResize(imgPath, nil), "expanded image should trigger resize2fs")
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
