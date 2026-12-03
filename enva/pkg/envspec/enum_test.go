package envspec_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/nekomeowww/rc/enva/pkg/envspec"
)

func TestEnums(t *testing.T) {
	t.Parallel()

	t.Run("accepts only the listed values", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name    string
			valid   bool
			invalid bool
		}{
			{
				name:    "OS",
				valid:   envspec.OSDarwin.Valid(),
				invalid: envspec.OS("plan9").Valid(),
			},
			{
				name:    "Arch",
				valid:   envspec.ArchARM64.Valid(),
				invalid: envspec.Arch("386").Valid(),
			},
			{
				name:    "OverlayKind",
				valid:   envspec.OverlayKindNix.Valid(),
				invalid: envspec.OverlayKind("volume").Valid(),
			},
			{
				name:    "PackageManager",
				valid:   envspec.PackageManagerPacman.Valid(),
				invalid: envspec.PackageManager("brew").Valid(),
			},
			{
				name:    "ToolManager",
				valid:   envspec.ToolManagerProto.Valid(),
				invalid: envspec.ToolManager("asdf").Valid(),
			},
			{
				name:    "EnvValueType",
				valid:   envspec.EnvValueTypeSecret.Valid(),
				invalid: envspec.EnvValueType("vault").Valid(),
			},
			{
				name:    "OptionKind",
				valid:   envspec.OptionKindInt64.Valid(),
				invalid: envspec.OptionKind("float64").Valid(),
			},
			{
				name:    "LockMode",
				valid:   envspec.LockModeFrozen.Valid(),
				invalid: envspec.LockMode("pinned").Valid(),
			},
			{
				name:    "SchemaVersion",
				valid:   envspec.SchemaVersionV1.Valid(),
				invalid: envspec.SchemaVersion("envspec/v2").Valid(),
			},
		}

		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()

				assert.True(t, c.valid)
				assert.False(t, c.invalid)
			})
		}
	})

	t.Run("treats the empty value as invalid", func(t *testing.T) {
		t.Parallel()

		assert.False(t, envspec.OS("").Valid())
		assert.False(t, envspec.ToolManager("").Valid())
	})

	t.Run("prints the wire value", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, "linux", envspec.OSLinux.String())
		assert.Equal(t, "envspec/v1", envspec.SchemaVersionV1.String())
		assert.Equal(t, "feature", envspec.SystemLayerKindFeature.String())
	})

	t.Run("tells built overlay kinds from mounted ones", func(t *testing.T) {
		t.Parallel()

		assert.True(t, envspec.OverlayKindPixi.Built())
		assert.True(t, envspec.OverlayKindProto.Built())
		assert.True(t, envspec.OverlayKindNix.Built())
		assert.False(t, envspec.OverlayKindOCI.Built())
		assert.False(t, envspec.OverlayKindWeights.Built())
	})
}
