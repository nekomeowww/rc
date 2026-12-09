package overlays

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/builder/step"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
)

type fakeBuilder struct {
	kind envspec.OverlayKind
}

func (b fakeBuilder) Kind() envspec.OverlayKind {
	return b.kind
}

func (fakeBuilder) Tools() []string {
	return nil
}

func (fakeBuilder) Files(ov envspec.OverlayRef) map[string]string {
	return ov.Files
}

func (fakeBuilder) InstallStep(Input) step.Step {
	return step.Step{}
}

func (fakeBuilder) ReadActivation(Input) (*envspec.ActivationSpec, error) {
	return nil, nil
}

func TestRegistry(t *testing.T) {
	t.Parallel()

	t.Run("looks builders up by kind", func(t *testing.T) {
		t.Parallel()

		reg, err := NewRegistry(fakeBuilder{
			kind: envspec.OverlayKindPixi,
		})
		require.NoError(t, err)

		b, ok := reg.Lookup(envspec.OverlayKindPixi)
		assert.True(t, ok)
		assert.Equal(t, envspec.OverlayKindPixi, b.Kind())

		_, ok = reg.Lookup(envspec.OverlayKindNix)
		assert.False(t, ok)
	})

	t.Run("rejects a second builder of a kind", func(t *testing.T) {
		t.Parallel()

		_, err := NewRegistry(
			fakeBuilder{
				kind: envspec.OverlayKindPixi,
			},
			fakeBuilder{
				kind: envspec.OverlayKindPixi,
			},
		)
		require.Error(t, err)
	})

	t.Run("rejects a kind that is mounted, not built", func(t *testing.T) {
		t.Parallel()

		_, err := NewRegistry(fakeBuilder{
			kind: envspec.OverlayKindOCI,
		})
		require.Error(t, err)
	})
}
