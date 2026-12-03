package envspec_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/nekomeowww/rc/envbuild/pkg/envspec"
)

func TestPlatformSpec(t *testing.T) {
	t.Parallel()

	t.Run("rejects an invalid platform", func(t *testing.T) {
		t.Parallel()

		badOS := minimalSpec()
		badOS.Platform.OS = "freebsd"
		requireFieldError(t, badOS.Validate(), "platform.os", envspec.RuleEnum)

		badArch := minimalSpec()
		badArch.Platform.Arch = "386"
		requireFieldError(t, badArch.Validate(), "platform.arch", envspec.RuleEnum)
	})

	t.Run("converts to an OCI platform", func(t *testing.T) {
		t.Parallel()

		p := envspec.PlatformSpec{
			OS:   envspec.OSLinux,
			Arch: envspec.ArchARM64,
			Libc: "musl",
		}
		got := p.OCI()
		assert.Equal(t, "linux", got.OS)
		assert.Equal(t, "arm64", got.Architecture)
		assert.Empty(t, got.Variant)
	})
}
