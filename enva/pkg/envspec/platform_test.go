package envspec

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPlatformSpec(t *testing.T) {
	t.Parallel()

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
