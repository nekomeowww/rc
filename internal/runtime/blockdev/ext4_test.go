package blockdev

import (
	"context"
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
