package utils

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMergeEnv(t *testing.T) {
	t.Parallel()

	t.Run("replaces variables in place and appends new ones in name order", func(t *testing.T) {
		t.Parallel()

		environ := []string{
			"PATH=/usr/bin:/bin",
			"HOME=/root",
			"TERM",
		}

		merged := MergeEnv(environ, map[string]string{
			"ZED":  "z",
			"HOME": "/home/agent",
			"ABC":  "a=b",
		})

		assert.Equal(t, []string{
			"PATH=/usr/bin:/bin",
			"HOME=/home/agent",
			"TERM",
			"ABC=a=b",
			"ZED=z",
		}, merged)
		assert.Equal(t, "HOME=/root", environ[1], "environ must not change")
	})

	t.Run("formats a map alone in name order", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, []string{
			"A=1",
			"B=2",
		}, MergeEnv(nil, map[string]string{
			"B": "2",
			"A": "1",
		}))
	})

	t.Run("keeps environ without variables to set", func(t *testing.T) {
		t.Parallel()

		environ := []string{
			"PATH=/bin",
		}

		assert.Equal(t, environ, MergeEnv(environ, nil))
	})
}
