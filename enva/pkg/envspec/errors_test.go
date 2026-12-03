package envspec

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestFieldError(t *testing.T) {
	t.Parallel()

	t.Run("prefixes the message with the path", func(t *testing.T) {
		t.Parallel()

		err := &FieldError{
			Path: testOverlayName,
			Rule: RuleRequired,
			Msg:  "must not be empty",
		}
		assert.Equal(t, "overlays[0].name: must not be empty", err.Error())
	})

	t.Run("prints only the message without a path", func(t *testing.T) {
		t.Parallel()

		err := &FieldError{
			Rule: RuleRequired,
			Msg:  "must not be empty",
		}
		assert.Equal(t, "must not be empty", err.Error())
	})
}
