package jcs_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/encoding/jcs"
)

func TestCanonicalizeBytes(t *testing.T) {
	t.Parallel()

	t.Run("sorts keys by UTF-16 code units", func(t *testing.T) {
		t.Parallel()

		// RFC 8785 Section 3.2.3 sorting test vector:
		// UTF-16 code units place U+1F600 (surrogate 0xD83D 0xDE00) before U+E000..U+FFFF.
		input := []byte(`{
			"\r": "Carriage Return",
			"1": "One",
			"\u0080": "Control",
			"\ufb33": "Hebrew Letter Dalet With Dagesh",
			"\ud83d\ude00": "Emoji: Grinning Face",
			"\u20ac": "Euro Sign",
			"a": "Small a",
			"A": "Capital A"
		}`)

		got, err := jcs.CanonicalizeBytes(input)
		require.NoError(t, err)

		want := `{"\r":"Carriage Return","1":"One","A":"Capital A","a":"Small a",` +
			`"` + "\u0080" + `":"Control","` + "\u20ac" + `":"Euro Sign",` +
			`"` + "\U0001f600" + `":"Emoji: Grinning Face",` +
			`"` + "\ufb33" + `":"Hebrew Letter Dalet With Dagesh"}`
		assert.Equal(t, want, string(got))
	})
}

func TestCanonicalize(t *testing.T) {
	t.Parallel()

	t.Run("sorts struct fields and leaves HTML characters unescaped", func(t *testing.T) {
		t.Parallel()

		v := struct {
			Zeta  string         `json:"zeta"`
			Alpha map[string]int `json:"alpha"`
		}{
			Zeta: "<a&b>",
			Alpha: map[string]int{
				"b": 2,
				"a": 1,
			},
		}

		got, err := jcs.Canonicalize(v)
		require.NoError(t, err)
		assert.JSONEq(t, `{"alpha":{"a":1,"b":2},"zeta":"<a&b>"}`, string(got))
	})
}
