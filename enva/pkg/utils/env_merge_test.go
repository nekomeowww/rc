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

	// ROOT CAUSE:
	//
	// MergeEnv matched env keys with exact map lookup while LookupEnv matched
	// case-insensitively for Windows variables like Path vs PATH. Merging
	// "PATH" over "Path=..." appended a duplicate entry instead of replacing
	// the existing variable in place.
	//
	// MergeEnv now falls back to case-insensitive key matching when no exact
	// match exists, replacing the existing entry in place and keeping its key.
	t.Run("replaces case-insensitively matching Windows keys without duplicating", func(t *testing.T) {
		t.Parallel()

		environ := []string{
			"Path=C:\\Windows\\System32",
			"UserProfile=C:\\Users\\old",
		}

		merged := MergeEnv(environ, map[string]string{
			"PATH":        "C:\\Tools;C:\\Windows\\System32",
			"USERPROFILE": "C:\\Users\\agent",
			"EXTRA":       "1",
		})

		assert.Equal(t, []string{
			"Path=C:\\Tools;C:\\Windows\\System32",
			"UserProfile=C:\\Users\\agent",
			"EXTRA=1",
		}, merged)
	})

	t.Run("prefers exact match when both cases are present", func(t *testing.T) {
		t.Parallel()

		environ := []string{
			"foo=old1",
			"FOO=old2",
		}

		merged := MergeEnv(environ, map[string]string{
			"foo": "new1",
			"FOO": "new2",
		})

		assert.Equal(t, []string{
			"foo=new1",
			"FOO=new2",
		}, merged)
	})
}

func TestLookupEnv(t *testing.T) {
	t.Parallel()

	environ := []string{
		"HOME=/home/user",
		"Path=/usr/local/bin:/usr/bin",
	}

	t.Run("finds case-insensitively and keeps stored key", func(t *testing.T) {
		t.Parallel()

		key, value, found := LookupEnv(environ, "PATH")
		assert.True(t, found)
		assert.Equal(t, "Path", key)
		assert.Equal(t, "/usr/local/bin:/usr/bin", value)
	})

	t.Run("returns not found when absent", func(t *testing.T) {
		t.Parallel()

		key, value, found := LookupEnv(environ, "MISSING")
		assert.False(t, found)
		assert.Empty(t, key)
		assert.Empty(t, value)
	})
}
