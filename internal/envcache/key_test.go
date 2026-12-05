package envcache

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/plan"
)

const (
	testRepository  = "github.com/example/app"
	testCheckout    = "/workspace/app"
	testMiseVersion = "2026.12.3"
	testNode        = "node"
	testNodeVersion = "24.11.0"
)

// testRepositoryFS is a repository with shared tools, a pixi environment,
// and a pnpm project.
func testRepositoryFS() fstest.MapFS {
	return fstest.MapFS{
		".tool-versions": {
			Data: []byte("nodejs 24.11.0\npnpm 12.4.1\n"),
		},
		"pixi.toml": {
			Data: []byte("[workspace]\nname = \"app\"\nchannels = [\"conda-forge\"]\nplatforms = [\"linux-64\"]\n"),
		},
		"pixi.lock": {
			Data: []byte("version: 6\n"),
		},
		"package.json": {
			Data: []byte(`{"name":"app","packageManager":"pnpm@12.4.1"}`),
		},
		"pnpm-lock.yaml": {
			Data: []byte("lockfileVersion: '9.0'\n"),
		},
		"src/index.ts": {
			Data: []byte("export const answer = 42\n"),
		},
	}
}

func testScope() Scope {
	return Scope{
		Repository: testRepository,
		Checkout:   testCheckout,
		Platform: envspec.PlatformSpec{
			OS:   envspec.OSLinux,
			Arch: envspec.ArchAMD64,
		},
		Installers: map[plan.UnitKind]string{
			plan.UnitKindTool: testMiseVersion,
			plan.UnitKindPixi: "0.86.0",
			plan.UnitKindUV:   "0.11.7",
			plan.UnitKindPNPM: "12.6.0",
		},
	}
}

func computeKeys(t *testing.T, fsys fstest.MapFS, scope Scope) map[string]Key {
	t.Helper()

	units, err := plan.Compute(t.Context(), fsys)
	require.NoError(t, err)
	keys, err := ComputeKeys(units, scope)
	require.NoError(t, err)

	return keys
}

func TestComputeKeys(t *testing.T) {
	t.Parallel()

	t.Run("keys every unit of a plan by kind", func(t *testing.T) {
		t.Parallel()

		keys := computeKeys(t, testRepositoryFS(), testScope())

		require.Len(t, keys, 4)
		for id, key := range keys {
			_, err := ParseKey(key.String())
			require.NoError(t, err, id)
		}
		assert.Equal(t, plan.UnitKindTool, keys[".:tool/node"].Kind())
		assert.Equal(t, plan.UnitKindPixi, keys[".:pixi/default"].Kind())
		assert.Equal(t, plan.UnitKindPNPM, keys[".:pnpm"].Kind())
	})

	t.Run("computes the same keys for the same inputs", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t,
			computeKeys(t, testRepositoryFS(), testScope()),
			computeKeys(t, testRepositoryFS(), testScope()),
		)
	})

	t.Run("keeps the keys when only source files change", func(t *testing.T) {
		t.Parallel()

		changed := testRepositoryFS()
		changed["src/index.ts"] = &fstest.MapFile{
			Data: []byte("export const answer = 43\n"),
		}
		changed["README.md"] = &fstest.MapFile{
			Data: []byte("# app\n"),
		}

		assert.Equal(t,
			computeKeys(t, testRepositoryFS(), testScope()),
			computeKeys(t, changed, testScope()),
		)
	})

	t.Run("keys a path dependent unit by the checkout path", func(t *testing.T) {
		t.Parallel()

		moved := testScope()
		moved.Checkout = "/workspace/app-2"
		before := computeKeys(t, testRepositoryFS(), testScope())
		after := computeKeys(t, testRepositoryFS(), moved)

		assert.NotEqual(t, before[".:pixi/default"], after[".:pixi/default"], "a pixi environment records its path")
		assert.Equal(t, before[".:pnpm"], after[".:pnpm"], "a pnpm store does not")
		assert.Equal(t, before[".:tool/node"], after[".:tool/node"])
	})

	t.Run("shares tool keys between repositories with the same tools", func(t *testing.T) {
		t.Parallel()

		other := Scope{
			Repository: "gitlab.example.com/group/other",
			Checkout:   "/workspace/other",
			Platform:   testScope().Platform,
			Installers: testScope().Installers,
		}
		app := computeKeys(t, testRepositoryFS(), testScope())
		otherKeys := computeKeys(t, fstest.MapFS{
			".tool-versions": {
				Data: []byte("nodejs 24.11.0\npnpm 12.4.1\n"),
			},
		}, other)

		assert.Equal(t, app[".:tool/node"], otherKeys[".:tool/node"])
		assert.Equal(t, app[".:tool/pnpm"], otherKeys[".:tool/pnpm"])
	})

	t.Run("scopes a tool from a repository plugin to its project", func(t *testing.T) {
		t.Parallel()

		fsys := fstest.MapFS{
			"mise.toml": {
				Data: []byte("[plugins]\ngodot = \"https://example.com/vfox-godot.git\"\n\n[tools]\ngodot = \"4.7.2\"\n"),
			},
		}
		other := testScope()
		other.Repository = "github.com/example/other"

		assert.NotEqual(t,
			computeKeys(t, fsys, testScope())[".:tool/godot"],
			computeKeys(t, fsys, other)[".:tool/godot"],
		)
	})

	t.Run("changes the key of a project environment and only it when its lock changes", func(t *testing.T) {
		t.Parallel()

		changed := testRepositoryFS()
		changed["pnpm-lock.yaml"] = &fstest.MapFile{
			Data: []byte("lockfileVersion: '9.0'\n\nimporters: {}\n"),
		}
		before := computeKeys(t, testRepositoryFS(), testScope())
		after := computeKeys(t, changed, testScope())

		assert.NotEqual(t, before[".:pnpm"], after[".:pnpm"])
		assert.Equal(t, before[".:pixi/default"], after[".:pixi/default"])
		assert.Equal(t, before[".:tool/node"], after[".:tool/node"])
	})

	t.Run("changes the key of a project environment when a tool it requires changes", func(t *testing.T) {
		t.Parallel()

		changed := testRepositoryFS()
		changed[".tool-versions"] = &fstest.MapFile{
			Data: []byte("nodejs 24.12.0\npnpm 12.4.1\n"),
		}
		before := computeKeys(t, testRepositoryFS(), testScope())
		after := computeKeys(t, changed, testScope())

		assert.NotEqual(t, before[".:tool/node"], after[".:tool/node"])
		assert.NotEqual(t, before[".:pnpm"], after[".:pnpm"])
		assert.Equal(t, before[".:pixi/default"], after[".:pixi/default"])
	})

	t.Run("changes the keys of an installer's units when the installer changes", func(t *testing.T) {
		t.Parallel()

		bumped := testScope()
		bumped.Installers = map[plan.UnitKind]string{
			plan.UnitKindTool: testMiseVersion,
			plan.UnitKindPixi: "0.87.0",
			plan.UnitKindUV:   "0.11.7",
			plan.UnitKindPNPM: "12.6.0",
		}
		before := computeKeys(t, testRepositoryFS(), testScope())
		after := computeKeys(t, testRepositoryFS(), bumped)

		assert.NotEqual(t, before[".:pixi/default"], after[".:pixi/default"])
		assert.Equal(t, before[".:pnpm"], after[".:pnpm"])
		assert.Equal(t, before[".:tool/node"], after[".:tool/node"])
	})

	t.Run("changes every key with the platform", func(t *testing.T) {
		t.Parallel()

		arm := testScope()
		arm.Platform.Arch = envspec.ArchARM64
		before := computeKeys(t, testRepositoryFS(), testScope())
		after := computeKeys(t, testRepositoryFS(), arm)

		for id := range before {
			assert.NotEqual(t, before[id], after[id], id)
		}
	})

	t.Run("keeps the key schema stable", func(t *testing.T) {
		t.Parallel()

		keys, err := ComputeKeys([]plan.Unit{
			{
				Kind:    plan.UnitKindTool,
				Name:    testNode,
				Version: testNodeVersion,
			},
		}, testScope())
		require.NoError(t, err)

		// The first 48 hex digits of the SHA-256 of
		// rc.envcache.key.v1:{"arch":"amd64","installer":"mise@2026.12.3","kind":"tool","name":"node","os":"linux","version":"24.11.0"}
		//
		// NOTICE: a change here orphans every published artifact. Bump
		// keyPrefix instead of changing the payload of a version.
		assert.Equal(t, Key("tool-d265427d5b7b69b532277989c3e34609598e853e38a3715e"), keys[".:tool/node"])
	})

	t.Run("leaves out a project environment without a lockfile", func(t *testing.T) {
		t.Parallel()

		keys := computeKeys(t, fstest.MapFS{
			"package.json": {
				Data: []byte(`{"packageManager":"pnpm@12.4.1"}`),
			},
			"pnpm-workspace.yaml": {
				Data: []byte("lockfile: false\n"),
			},
		}, testScope())

		assert.NotContains(t, keys, ".:pnpm")
		assert.Contains(t, keys, ".:tool/pnpm")
	})

	t.Run("rejects a scope that cannot key the plan", func(t *testing.T) {
		t.Parallel()

		units, err := plan.Compute(t.Context(), testRepositoryFS())
		require.NoError(t, err)

		tests := []struct {
			name  string
			scope func(*Scope)
			want  string
		}{
			{
				name: "no repository",
				scope: func(s *Scope) {
					s.Repository = ""
				},
				want: "repository",
			},
			{
				name: "relative checkout",
				scope: func(s *Scope) {
					s.Checkout = "workspace/app"
				},
				want: `checkout path "workspace/app"`,
			},
			{
				name: "unknown platform",
				scope: func(s *Scope) {
					s.Platform.OS = "plan9"
				},
				want: "platform",
			},
			{
				name: "missing installer version",
				scope: func(s *Scope) {
					s.Installers = map[plan.UnitKind]string{
						plan.UnitKindTool: testMiseVersion,
					}
				},
				want: `installer "pixi"`,
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()

				scope := testScope()
				tt.scope(&scope)
				_, err := ComputeKeys(units, scope)
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.want)
			})
		}
	})
}

func TestParseKey(t *testing.T) {
	t.Parallel()

	key, err := ParseKey("uv-0123456789abcdef0123456789abcdef0123456789abcdef")
	require.NoError(t, err)
	assert.Equal(t, plan.UnitKindUV, key.Kind())
	assert.Equal(t, 3, key.Layer())

	for _, bad := range []string{
		"",
		"npm-0123456789abcdef0123456789abcdef0123456789abcdef",
		"uv-0123",
		"uv-0123456789ABCDEF0123456789abcdef0123456789abcdef",
	} {
		_, err := ParseKey(bad)
		assert.Error(t, err, bad)
	}
}
