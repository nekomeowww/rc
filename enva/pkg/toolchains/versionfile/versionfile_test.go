package versionfile

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParse(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		data string
		want []string
	}{
		{
			name: "reads one version per line",
			data: "3.13.1\n3.12\n",
			want: []string{
				"3.13.1",
				"3.12",
			},
		},
		{
			name: "drops a byte-order mark, comments, and blank lines",
			data: "\ufeff# pinned for CI\n\n  22.11.0   # LTS\n",
			want: []string{
				"22.11.0",
			},
		},
		{
			name: "keeps a # that is part of a version",
			data: "ref#v1.2\n",
			want: []string{
				"ref#v1.2",
			},
		},
		{
			name: "reads nothing from a file of comments",
			data: "# nothing\n",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, Parse([]byte(tc.data)))
		})
	}
}

func TestRead(t *testing.T) {
	t.Parallel()

	fsys := fstest.MapFS{
		".nvmrc": &fstest.MapFile{
			Data: []byte("v22\nv20\n"),
		},
		".python-version": &fstest.MapFile{
			Data: []byte("# empty\n"),
		},
	}

	tests := []struct {
		name string
		file string
		want string
	}{
		{
			name: "returns the first version",
			file: ".nvmrc",
			want: "v22",
		},
		{
			name: "returns nothing for a file without a version",
			file: ".python-version",
		},
		{
			name: "returns nothing for a missing file",
			file: ".ruby-version",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := Read(fsys, tc.file)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestFindNumber(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		text string
		want string
	}{
		{
			name: "finds the version after a prefix",
			text: "python-3.11.4\n",
			want: "3.11.4",
		},
		{
			name: "keeps at most three components",
			text: "1.2.3.4",
			want: "1.2.3",
		},
		{
			name: "finds nothing in a channel name",
			text: "stable",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, FindNumber(tc.text))
		})
	}
}
