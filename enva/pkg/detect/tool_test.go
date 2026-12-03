package detect

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTool(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		sources []VersionSource
		want    Result
	}{
		{
			name: "takes the first source with a version",
			sources: []VersionSource{
				{
					Source: ".nvmrc",
				},
				{
					Version: " 22 ",
					Source:  "package.json > engines > node",
				},
				{
					Version: "lts",
					Source:  testPackageJSON,
				},
			},
			want: Result{
				Group:   GroupTool,
				Name:    testNode,
				Version: "22",
				Source:  "package.json > engines > node",
			},
		},
		{
			name: "leaves the version empty without a source",
			want: Result{
				Group: GroupTool,
				Name:  testNode,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, Tool(testNode, tc.sources...))
		})
	}
}

func TestFindFirst(t *testing.T) {
	t.Parallel()

	fsys := fstest.MapFS{
		testGoMod: &fstest.MapFile{
			Data: []byte("module example.com/demo\n"),
		},
		"config/environment.rb": &fstest.MapFile{},
	}

	tests := []struct {
		name  string
		names []string
		want  string
	}{
		{
			name: "returns the first name that exists",
			names: []string{
				testPackageJSON,
				testGoMod,
				"config/environment.rb",
			},
			want: testGoMod,
		},
		{
			name: "finds a directory",
			names: []string{
				"config",
			},
			want: "config",
		},
		{
			name: "returns nothing when no name exists",
			names: []string{
				"Cargo.toml",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := FindFirst(fsys, tc.names...)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}
