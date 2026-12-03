package envspec

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const echoScript = "echo hi"

func TestSystemLayer(t *testing.T) {
	t.Parallel()

	t.Run("derives its kind from the field it sets", func(t *testing.T) {
		t.Parallel()

		feature := SystemLayer{
			Feature: &DevContainerFeature{
				Ref: "ghcr.io/devcontainers/features/go:1",
			},
		}
		run := SystemLayer{
			Run: echoScript,
		}

		assert.Equal(t, SystemLayerKindFeature, feature.Kind())
		assert.Equal(t, SystemLayerKindRun, run.Kind())
		assert.Empty(t, SystemLayer{Run: "  "}.Kind())
	})
}

func TestBaseSpecResolveImageRef(t *testing.T) {
	t.Parallel()

	t.Run("returns the base image", func(t *testing.T) {
		t.Parallel()

		ref, err := BaseSpec{
			Image: " registry.example.com/rc/base:v2 ",
		}.ResolveImageRef(nil)
		require.NoError(t, err)
		assert.Equal(t, "registry.example.com/rc/base:v2", ref)
	})

	t.Run("looks a preset up in the catalog", func(t *testing.T) {
		t.Parallel()

		base := BaseSpec{
			Preset: "default",
		}
		ref, err := base.ResolveImageRef(map[string]string{
			"default": "registry.example.com/rc/base:v2",
		})
		require.NoError(t, err)
		assert.Equal(t, "registry.example.com/rc/base:v2", ref)

		_, err = base.ResolveImageRef(nil)
		assert.ErrorContains(t, err, `base preset "default" not found`)
	})
}
