package proto

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/detect"
)

func TestDetector(t *testing.T) {
	t.Parallel()

	t.Run("reports nothing without .prototools", func(t *testing.T) {
		t.Parallel()

		got, err := Detector{}.Detect(t.Context(), fstest.MapFS{})
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("reports an overlay holding .prototools", func(t *testing.T) {
		t.Parallel()

		const tools = "node = \"22\"\n"
		got, err := Detector{}.Detect(t.Context(), fstest.MapFS{
			ToolsFile: &fstest.MapFile{
				Data: []byte(tools),
			},
		})
		require.NoError(t, err)
		assert.Equal(t, []detect.Result{
			{
				Group:  detect.GroupOverlay,
				Name:   Name,
				Source: ToolsFile,
				Files: map[string]string{
					ToolsFile: tools,
				},
			},
		}, got)
	})
}
