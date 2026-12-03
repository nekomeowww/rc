package toolversions

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestParse(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		data string
		want []Tool
	}{
		{
			name: "reads tools in file order with their fallback versions",
			data: "ruby 2.5.3\nnodejs 22.1.0 20 system\n",
			want: []Tool{
				{
					Name: "ruby",
					Versions: []string{
						"2.5.3",
					},
				},
				{
					Name: "nodejs",
					Versions: []string{
						"22.1.0",
						"20",
						"system",
					},
				},
			},
		},
		{
			name: "drops comments, blank lines, and tools without a version",
			data: "# pinned\n\npython 3.13 # inline\nlonely\n\tgolang\t1.26.0  \n",
			want: []Tool{
				{
					Name: "python",
					Versions: []string{
						"3.13",
					},
				},
				{
					Name: "golang",
					Versions: []string{
						"1.26.0",
					},
				},
			},
		},
		{
			name: "reads nothing from an empty file",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, Parse([]byte(tc.data)))
		})
	}
}

func TestToolVersion(t *testing.T) {
	t.Parallel()

	t.Run("returns the first version", func(t *testing.T) {
		t.Parallel()

		tool := Tool{
			Name: "nodejs",
			Versions: []string{
				"22",
				"20",
			},
		}
		assert.Equal(t, "22", tool.Version())
	})
}
