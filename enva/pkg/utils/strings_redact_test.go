package utils

import (
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRedactWriter(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// Step output reached the build log and the failing step's log tail in
	// the WorkspaceSetupJob status unfiltered, secrets included.
	//
	// The redactor buffers by line, so a secret split across writes, or a
	// multi-line one, is still replaced with ***.
	t.Run("catches secrets split across writes", func(t *testing.T) {
		t.Parallel()

		var out strings.Builder

		r := NewRedactWriter(&out, map[string][]byte{
			"token": []byte("s3cr3t-value"),
			"key":   []byte("-----BEGIN KEY-----\nabcdefgh\n-----END KEY-----\n"),
		})
		for _, chunk := range []string{
			"token=s3cr",
			"3t-value ok\n",
			"-----BEGIN KEY-----\nabcdefgh\n",
			"tail without newline s3cr3t-value",
		} {
			_, err := r.Write([]byte(chunk))
			require.NoError(t, err)
		}

		require.NoError(t, r.Flush())

		assert.Equal(t, "token=*** ok\n***\n***\ntail without newline ***", out.String())
	})

	t.Run("replaces a secret that contains another whole", func(t *testing.T) {
		t.Parallel()

		r := NewRedactWriter(io.Discard, map[string][]byte{
			"short": []byte("abc"),
			"long":  []byte("abcdef"),
		})

		assert.Equal(t, "x *** y ***", r.Redact("x abcdef y abc"))
	})

	t.Run("passes output through without secrets", func(t *testing.T) {
		t.Parallel()

		r := NewRedactWriter(io.Discard, nil)

		assert.Equal(t, "plain", r.Redact("plain"))
	})
}
