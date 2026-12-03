package envspec_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/nekomeowww/rc/envbuild/pkg/envspec"
)

func TestFieldError(t *testing.T) {
	t.Parallel()

	t.Run("prefixes the message with the path", func(t *testing.T) {
		t.Parallel()

		err := &envspec.FieldError{
			Path: testOverlayName,
			Rule: envspec.RuleRequired,
			Msg:  "must not be empty",
		}
		assert.Equal(t, "overlays[0].name: must not be empty", err.Error())
	})

	t.Run("prints only the message without a path", func(t *testing.T) {
		t.Parallel()

		err := &envspec.FieldError{
			Rule: envspec.RuleRequired,
			Msg:  "must not be empty",
		}
		assert.Equal(t, "must not be empty", err.Error())
	})
}
