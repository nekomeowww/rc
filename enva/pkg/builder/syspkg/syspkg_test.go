package syspkg

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/envspec"
)

const curl = "curl"

func TestComposeInstallStep(t *testing.T) {
	t.Parallel()

	t.Run("installs with the named package manager", func(t *testing.T) {
		t.Parallel()

		s, err := ComposeInstallStep(envspec.PackageManagerAPK, []string{
			curl,
			"git lfs",
		})
		require.NoError(t, err)

		assert.Equal(t, "install-packages", s.Name)
		assert.Equal(t, "apk add --no-cache curl 'git lfs'", s.Script)
	})

	t.Run("tries every package manager in auto mode", func(t *testing.T) {
		t.Parallel()

		s, err := ComposeInstallStep(envspec.PackageManagerAuto, []string{
			curl,
		})
		require.NoError(t, err)

		assert.Equal(t, `if command -v apt-get >/dev/null 2>&1; then `+
			`export DEBIAN_FRONTEND=noninteractive && apt-get update && apt-get install -y --no-install-recommends curl; `+
			`elif command -v apk >/dev/null 2>&1; then apk add --no-cache curl; `+
			`elif command -v dnf >/dev/null 2>&1; then dnf install -y curl && dnf clean all; `+
			`elif command -v pacman >/dev/null 2>&1; then pacman -Sy --noconfirm curl; `+
			`else echo "no supported package manager found" >&2; exit 1; fi`, s.Script)
	})

	t.Run("has an installer for every package manager", func(t *testing.T) {
		t.Parallel()

		for _, manager := range []envspec.PackageManager{
			envspec.PackageManagerAPT,
			envspec.PackageManagerAPK,
			envspec.PackageManagerDNF,
			envspec.PackageManagerPacman,
		} {
			_, err := ComposeInstallStep(manager, []string{
				curl,
			})
			require.NoError(t, err, manager)
		}
	})

	t.Run("rejects an unknown package manager", func(t *testing.T) {
		t.Parallel()

		_, err := ComposeInstallStep(envspec.PackageManager("brew"), nil)
		require.Error(t, err)
	})
}
