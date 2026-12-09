package envspec

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPackageManagerOS(t *testing.T) {
	t.Parallel()

	for _, m := range append(slices.Clone(packageManagerValues), "") {
		assert.Equal(t, OSLinux, m.OS(), "package manager %q", m)
	}

	assert.Equal(t, OS(""), PackageManager("brew").OS())
}
