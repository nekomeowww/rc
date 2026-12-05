package builder

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/detect"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
)

func TestFindUnsupportedFields(t *testing.T) {
	t.Parallel()

	spec := &envspec.EnvSpec{
		Platform: envspec.PlatformSpec{
			Libc:          "glibc",
			CUDADriverMin: "550",
		},
		Overlays: []envspec.OverlayRef{
			{
				Name: "py",
				Kind: envspec.OverlayKindPixi,
			},
			{
				Name:    "tools",
				Kind:    envspec.OverlayKindProto,
				Default: true,
			},
			{
				Name: "image",
				Kind: envspec.OverlayKindOCI,
			},
			{
				Name: "llama",
				Kind: envspec.OverlayKindWeights,
			},
			{
				Name: "nix",
				Kind: envspec.OverlayKindNix,
			},
		},
		UserSpace: &envspec.UserSpec{
			Dotfiles:    &envspec.DotfilesSpec{},
			Maintenance: []envspec.LifecycleStep{{Run: "apt-get upgrade -y"}},
			ToolManager: envspec.ToolManagerMise,
		},
	}

	assert.Equal(t, []string{
		"platform.libc",
		"platform.cudaDriverMin",
		"overlays[1].default",
		"overlays[2].kind",
		"overlays[3].kind",
		"overlays[4].kind",
		"userSpace.dotfiles",
		"userSpace.maintenance",
	}, FindUnsupportedFields(spec), "mise installs userSpace.tools")
	assert.Equal(t, []string{
		"userSpace.toolManager",
	}, FindUnsupportedFields(&envspec.EnvSpec{
		UserSpace: &envspec.UserSpec{
			ToolManager: envspec.ToolManagerProto,
		},
	}), "only mise installs userSpace.tools")
	assert.Empty(t, FindUnsupportedFields(&envspec.EnvSpec{}))
}

// TestFindUnsupportedFieldsAcceptsDetectedEnvSpecs keeps a repository's
// detected EnvSpec buildable: detection must not set a field that Apply
// rejects.
func TestFindUnsupportedFieldsAcceptsDetectedEnvSpecs(t *testing.T) {
	t.Parallel()

	spec, err := envspec.NewFromDetection(detect.Results{
		{
			Group:  detect.GroupOverlay,
			Name:   string(envspec.OverlayKindPixi),
			Source: envspec.PixiManifestFile,
			Files:  map[string]string{envspec.PixiManifestFile: "[workspace]\nname = \"py\"\n"},
		},
		{
			Group: detect.GroupOverlay,
			Name:  string(envspec.OverlayKindProto),
			Files: map[string]string{envspec.ProtoToolsFile: "node = \"22\"\n"},
		},
		{
			Group: detect.GroupToolManager,
			Name:  string(envspec.ToolManagerMise),
		},
		{
			Group:   detect.GroupTool,
			Name:    "deno",
			Version: "2",
		},
	})
	require.NoError(t, err)
	require.Len(t, spec.Overlays, 2)

	assert.Empty(t, FindUnsupportedFields(spec))
}
