package envspec_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/step"
)

const echoScript = "echo hi"

func TestSystemLayer(t *testing.T) {
	t.Parallel()

	t.Run("derives its kind from the field it sets", func(t *testing.T) {
		t.Parallel()

		feature := envspec.SystemLayer{
			Feature: &envspec.DevContainerFeature{
				Ref: "ghcr.io/devcontainers/features/go:1",
			},
		}
		run := envspec.SystemLayer{
			Run: echoScript,
		}

		assert.Equal(t, envspec.SystemLayerKindFeature, feature.Kind())
		assert.Equal(t, envspec.SystemLayerKindRun, run.Kind())
		assert.Empty(t, envspec.SystemLayer{Run: "  "}.Kind())
	})

	t.Run("names a run step after the layer or its index", func(t *testing.T) {
		t.Parallel()

		named := envspec.SystemLayer{
			Name: "make-tools",
			Run:  "make tools",
		}
		unnamed := envspec.SystemLayer{
			Run: echoScript,
		}

		assert.Equal(t, step.Step{
			Name:   "make-tools",
			Script: "make tools",
		}, named.RunStep(0))
		assert.Equal(t, step.Step{
			Name:   "system-run-2",
			Script: echoScript,
		}, unnamed.RunStep(2))
	})
}

func TestBaseSpecImageRef(t *testing.T) {
	t.Parallel()

	t.Run("returns the base image", func(t *testing.T) {
		t.Parallel()

		ref, err := envspec.BaseSpec{
			Image: " registry.example.com/rc/base:v2 ",
		}.ImageRef(nil)
		require.NoError(t, err)
		assert.Equal(t, "registry.example.com/rc/base:v2", ref)
	})

	t.Run("looks a preset up in the catalog", func(t *testing.T) {
		t.Parallel()

		base := envspec.BaseSpec{
			Preset: "default",
		}
		ref, err := base.ImageRef(map[string]string{
			"default": "registry.example.com/rc/base:v2",
		})
		require.NoError(t, err)
		assert.Equal(t, "registry.example.com/rc/base:v2", ref)

		_, err = base.ImageRef(nil)
		assert.ErrorContains(t, err, `base preset "default" not found`)
	})
}
