package fslayer

import (
	"strings"
	"testing"

	"github.com/moby/sys/mountinfo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMountPoints(t *testing.T) {
	t.Parallel()

	t.Run("lists mount points except the root, sorted", func(t *testing.T) {
		t.Parallel()

		//nolint:dupword // Linux /proc/self/mountinfo fstype + mount source fields repeat names.
		mounts := strings.Join([]string{
			"22 1 0:21 / / rw,relatime - overlay overlay rw",
			"23 22 0:22 / /proc rw,nosuid - proc proc rw",
			"24 22 0:23 / /dev rw - tmpfs tmpfs rw",
			"25 22 8:1 /pods/x/etc-hosts /etc/hosts rw - ext4 /dev/sda1 rw",
			"27 23 0:25 / /proc rw - proc proc rw",
		}, "\n")

		infos, err := mountinfo.GetMountsFromReader(strings.NewReader(mounts), nil)
		require.NoError(t, err)

		assert.Equal(t, []string{
			"/dev",
			"/etc/hosts",
			"/proc",
		}, mountPoints(infos))
	})

	t.Run("unescapes mount points", func(t *testing.T) {
		t.Parallel()

		//nolint:dupword // Linux /proc/self/mountinfo fstype + mount source fields repeat names.
		mounts := strings.Join([]string{
			"22 1 0:21 / / rw,relatime - overlay overlay rw",
			`26 22 0:24 / /run/rc/build\040secrets ro - tmpfs tmpfs ro`,
			`27 22 0:25 / /mnt/tab\011name rw - tmpfs tmpfs rw`,
			`28 22 0:26 / /mnt/new\012line rw - tmpfs tmpfs rw`,
			`29 22 0:27 / /mnt/back\134slash rw - tmpfs tmpfs rw`,
		}, "\n")

		infos, err := mountinfo.GetMountsFromReader(strings.NewReader(mounts), nil)
		require.NoError(t, err)

		assert.Equal(t, []string{
			`/mnt/back\slash`,
			"/mnt/new\nline",
			"/mnt/tab\tname",
			"/run/rc/build secrets",
		}, mountPoints(infos))
	})
}
