package builder

import (
	"testing"

	"github.com/stretchr/testify/assert"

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
	}, FindUnsupportedFields(spec), "tools and toolManager are another slice's")
	assert.Empty(t, FindUnsupportedFields(&envspec.EnvSpec{}))
}
