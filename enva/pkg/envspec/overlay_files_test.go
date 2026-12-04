package envspec

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestOverlayKindFiles(t *testing.T) {
	t.Parallel()

	t.Run("pins the input file names of EnvSpec v1", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, "pixi.toml", PixiManifestFile)
		assert.Equal(t, "pixi.lock", PixiLockFile)
		assert.Equal(t, ".prototools", ProtoToolsFile)
		assert.Equal(t, "mise.toml", MiseConfigFile)
		assert.Equal(t, ".tool-versions", ToolVersionsFile)
	})

	t.Run("lists the files each kind is built from", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			kind     OverlayKind
			required []string
			optional []string
		}{
			{
				kind: OverlayKindPixi,
				required: []string{
					PixiManifestFile,
				},
				optional: []string{
					PixiLockFile,
				},
			},
			{
				kind: OverlayKindProto,
				required: []string{
					ProtoToolsFile,
				},
			},
			{
				kind: OverlayKindMise,
				optional: []string{
					MiseConfigFile,
					ToolVersionsFile,
				},
			},
			{
				kind: OverlayKindNix,
			},
			{
				kind: OverlayKindOCI,
			},
			{
				kind: OverlayKindWeights,
			},
		}
		for _, tc := range cases {
			assert.Equal(t, tc.required, tc.kind.RequiredFiles(), tc.kind)
			assert.Equal(t, tc.optional, tc.kind.OptionalFiles(), tc.kind)
		}
	})
}
