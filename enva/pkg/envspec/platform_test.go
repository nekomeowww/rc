package envspec

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPlatformSpec(t *testing.T) {
	t.Parallel()

	t.Run("rejects an invalid platform", func(t *testing.T) {
		t.Parallel()

		badOS := minimalSpec()
		badOS.Platform.OS = "freebsd"
		requireFieldError(t, badOS.Validate(), "platform.os", RuleEnum)

		badArch := minimalSpec()
		badArch.Platform.Arch = "386"
		requireFieldError(t, badArch.Validate(), "platform.arch", RuleEnum)
	})

	t.Run("accepts an omitted OS as any OS", func(t *testing.T) {
		t.Parallel()

		spec := minimalSpec()
		spec.Platform.OS = ""
		require.NoError(t, spec.Validate())
		assert.Empty(t, spec.Platform.ToOCI().OS)
	})

	t.Run("converts to an OCI platform", func(t *testing.T) {
		t.Parallel()

		p := PlatformSpec{
			OS:   OSLinux,
			Arch: ArchARM64,
			Libc: "musl",
		}
		got := p.ToOCI()
		assert.Equal(t, "linux", got.OS)
		assert.Equal(t, "arm64", got.Architecture)
		assert.Empty(t, got.Variant)
	})
}
