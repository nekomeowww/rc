package plan

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/toolchains/packagejson"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/python"
)

const testNode = "node"

const testDigest = "sha256:0000000000000000000000000000000000000000000000000000000000000000"

func TestUnitKind(t *testing.T) {
	t.Parallel()

	t.Run("accepts only the listed kinds", func(t *testing.T) {
		t.Parallel()

		assert.True(t, UnitKindPNPM.Valid())
		assert.False(t, UnitKind("npm").Valid())
	})

	t.Run("puts tools in layer 2 and project environments in layer 3", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, 2, UnitKindTool.Layer())
		assert.Equal(t, 3, UnitKindPixi.Layer())
		assert.Equal(t, 3, UnitKindUV.Layer())
		assert.Equal(t, 3, UnitKindPNPM.Layer())
	})
}

func TestUnit(t *testing.T) {
	t.Parallel()

	t.Run("identifies a unit by directory, kind, and name", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, ".:tool/node", Unit{
			Kind: UnitKindTool,
			Name: testNode,
		}.ID())
		assert.Equal(t, "crates/a:pixi/cuda", Unit{
			Kind: UnitKindPixi,
			Dir:  "crates/a",
			Name: "cuda",
		}.ID())
		assert.Equal(t, "web:pnpm", Unit{
			Kind: UnitKindPNPM,
			Dir:  "web",
		}.ID())
	})

	t.Run("names the tool without its mise backend", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, "pnpm", Unit{
			Kind: UnitKindTool,
			Name: "npm:pnpm",
		}.Tool())
		assert.Equal(t, "node", Unit{
			Kind: UnitKindTool,
			Name: testNode,
		}.Tool())
	})

	t.Run("accepts a valid unit", func(t *testing.T) {
		t.Parallel()

		require.NoError(t, Unit{
			Kind:    UnitKindTool,
			Name:    testNode,
			Version: "22",
		}.Validate())
		require.NoError(t, Unit{
			Kind: UnitKindUV,
			Dir:  "py",
			Inputs: map[string]string{
				python.UVLockFile: testDigest,
			},
			LockFile: python.UVLockFile,
		}.Validate())
	})

	t.Run("rejects an invalid unit", func(t *testing.T) {
		t.Parallel()

		tests := []struct {
			name string
			unit Unit
			want string
		}{
			{
				name: "unknown kind",
				unit: Unit{
					Kind: "npm",
				},
				want: `unknown kind "npm"`,
			},
			{
				name: "tool without a name",
				unit: Unit{
					Kind:    UnitKindTool,
					Version: "22",
				},
				want: "has no name",
			},
			{
				name: "shared tool without a version",
				unit: Unit{
					Kind: UnitKindTool,
					Name: testNode,
				},
				want: "has no version",
			},
			{
				name: "directory outside the repository",
				unit: Unit{
					Kind: UnitKindPNPM,
					Dir:  "../web",
				},
				want: `directory "../web"`,
			},
			{
				name: "directory with backslash traversal",
				unit: Unit{
					Kind: UnitKindPNPM,
					Dir:  `..\..\web`,
				},
				want: `directory "..\\..\\web"`,
			},
			{
				name: "directory with drive volume",
				unit: Unit{
					Kind: UnitKindPNPM,
					Dir:  "C:web",
				},
				want: `directory "C:web"`,
			},
			{
				name: "input with backslash traversal",
				unit: Unit{
					Kind: UnitKindPNPM,
					Inputs: map[string]string{
						`..\..\package.json`: testDigest,
					},
				},
				want: `input "..\\..\\package.json"`,
			},
			{
				name: "input with drive volume",
				unit: Unit{
					Kind: UnitKindPNPM,
					Inputs: map[string]string{
						"C:package.json": testDigest,
					},
				},
				want: `input "C:package.json"`,
			},
			{
				name: "lockfile that is not an input",
				unit: Unit{
					Kind:     UnitKindPNPM,
					LockFile: "pnpm-lock.yaml",
				},
				want: `lockfile "pnpm-lock.yaml"`,
			},
			{
				name: "input that is not a digest",
				unit: Unit{
					Kind: UnitKindPNPM,
					Inputs: map[string]string{
						packagejson.JSONFile: "{}",
					},
				},
				want: `input "package.json"`,
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()

				err := tt.unit.Validate()
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.want)
			})
		}
	})
}
