package envspec

import (
	"testing"

	"github.com/stretchr/testify/assert"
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
				valid:   OSDarwin.Valid(),
				invalid: OS("plan9").Valid(),
			},
			{
				name:    "Arch",
				valid:   ArchARM64.Valid(),
				invalid: Arch("386").Valid(),
			},
			{
				name:    "OverlayKind",
				valid:   OverlayKindNix.Valid(),
				invalid: OverlayKind("volume").Valid(),
			},
			{
				name:    "PackageManager",
				valid:   PackageManagerPacman.Valid(),
				invalid: PackageManager("brew").Valid(),
			},
			{
				name:    "ToolManager",
				valid:   ToolManagerProto.Valid(),
				invalid: ToolManager("asdf").Valid(),
			},
			{
				name:    "EnvValueType",
				valid:   EnvValueTypeSecret.Valid(),
				invalid: EnvValueType("vault").Valid(),
			},
			{
				name:    "OptionKind",
				valid:   OptionKindInt64.Valid(),
				invalid: OptionKind("float64").Valid(),
			},
			{
				name:    "LockMode",
				valid:   LockModeFrozen.Valid(),
				invalid: LockMode("pinned").Valid(),
			},
			{
				name:    "SchemaVersion",
				valid:   SchemaVersionV1.Valid(),
				invalid: SchemaVersion("envspec/v2").Valid(),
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

		assert.False(t, OS("").Valid())
		assert.False(t, ToolManager("").Valid())
	})

	t.Run("prints the wire value", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, "linux", OSLinux.String())
		assert.Equal(t, "envspec/v1", SchemaVersionV1.String())
		assert.Equal(t, "feature", SystemLayerKindFeature.String())
	})

	t.Run("tells built overlay kinds from mounted ones", func(t *testing.T) {
		t.Parallel()

		assert.True(t, OverlayKindPixi.Built())
		assert.True(t, OverlayKindProto.Built())
		assert.True(t, OverlayKindNix.Built())
		assert.False(t, OverlayKindOCI.Built())
		assert.False(t, OverlayKindWeights.Built())
	})
}
