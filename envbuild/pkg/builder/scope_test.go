package builder

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func preparedTag(t *testing.T, scope string) string {
	t.Helper()

	builder, _, _, opts := newInPlaceTest(t, "")
	opts.CacheScope = scope
	prepared, err := builder.Prepare(context.Background(), opts)
	require.NoError(t, err)

	return prepared.EnvTagRef
}

func TestCacheScope(t *testing.T) {
	t.Parallel()

	t.Run("keeps artifacts of scopes apart", func(t *testing.T) {
		t.Parallel()

		tenantA := preparedTag(t, "principal/user/a")

		assert.Equal(t, tenantA, preparedTag(t, "principal/user/a"))
		assert.NotEqual(t, tenantA, preparedTag(t, "principal/user/b"))
		assert.NotEqual(t, tenantA, preparedTag(t, ""))
	})
}
