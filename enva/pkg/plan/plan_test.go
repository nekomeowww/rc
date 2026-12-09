package plan

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/mise"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/packagejson"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/python"
)

// testNodeUnit is the node unit of a mise.toml that pins node 24.11.0.
const testNodeUnit = ".:tool/node 24.11.0"

// describe returns u in one line, with input names but not their digests.
func describe(u Unit) string {
	var b strings.Builder

	fmt.Fprintf(&b, "%s", u.ID())

	if u.Version != "" {
		fmt.Fprintf(&b, " %s", u.Version)
	}

	if len(u.Inputs) > 0 {
		names := make([]string, 0, len(u.Inputs))

		for name := range u.Inputs {
			if name == u.LockFile {
				name += "(lock)"
			}

			names = append(names, name)
		}

		slices.Sort(names)
		fmt.Fprintf(&b, " inputs=%s", strings.Join(names, ","))
	}

	if len(u.Requires) > 0 {
		fmt.Fprintf(&b, " requires=%s", strings.Join(u.Requires, ","))
	}

	if u.ProjectScoped {
		b.WriteString(" projectScoped")
	}

	if u.NeedsSource {
		b.WriteString(" needsSource")
	}

	if u.PathDependent {
		b.WriteString(" pathDependent")
	}

	return b.String()
}

func describeAll(units []Unit) []string {
	out := make([]string, 0, len(units))
	for _, u := range units {
		out = append(out, describe(u))
	}

	return out
}

// TestComputeRepositories plans manifests trimmed from public repositories
// at the commits the repository detection benchmark and the six-repository
// Workspace trial measured.
func TestComputeRepositories(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		dir  string
		want []string
	}{
		{
			// A pnpm workspace with adapters/* members installs from the
			// members' manifests too, so it needs the source; the store it
			// fills does not embed the checkout path.
			// Trimmed from package.json, pnpm-workspace.yaml, pnpm-lock.yaml at
			// Source: https://github.com/honojs/hono/tree/717dc17cb80bff270ddc557614fe3c3e1b916a1f
			name: "hono",
			dir:  "hono",
			want: []string{
				".:tool/node 16",
				".:tool/pnpm 12.6.0",
				".:pnpm inputs=package.json,pnpm-lock.yaml(lock),pnpm-workspace.yaml requires=.:tool/node,.:tool/pnpm needsSource",
			},
		},
		{
			// The editable path dependency on the project itself needs the
			// source, and python comes from the pixi environment only.
			// Source: https://github.com/nekomeowww/template-python-pixi/tree/6d4ecbc64bd24a916660e8ac6250f42ade2665a4
			name: "template-python-pixi",
			dir:  "template-python-pixi",
			want: []string{
				".:pixi/default inputs=pixi.lock(lock),pixi.toml needsSource pathDependent",
			},
		},
		{
			// Every nested pixi workspace is a unit of its own, and an
			// unlocked one has no lockfile.
			// Trimmed from pixi.toml and crates/ports/nltk/pixi.toml at
			// Source: https://github.com/moeru-ai/ortts/tree/61631a64e72e0603a5ca0ea8135b307180966271
			name: "ortts",
			dir:  "ortts",
			want: []string{
				".:pixi/default inputs=pixi.toml pathDependent",
				"crates/ports/nltk:pixi/default inputs=pixi.toml pathDependent",
			},
		},
		{
			// The root tools are shared; godot comes from a repository
			// plugin, so its unit is scoped to the nested project and keyed
			// by its mise configuration.
			// Trimmed from .tool-versions, package.json, and
			// apps/stage-tamagotchi-kirie/mise.toml at
			// Source: https://github.com/moeru-ai/airi/tree/47f576c26a8377f6a65b87c3532b7ef003b69cd0
			name: "airi",
			dir:  "airi",
			want: []string{
				".:tool/dotnet 10",
				".:tool/node 26.12.1",
				".:tool/pnpm 11.24.0",
				"apps/stage-tamagotchi-kirie:tool/godot 4.7.2-stable_mono inputs=mise.toml projectScoped",
			},
		},
		{
			// The uv workspace root syncs its members, and the nested
			// example installs rerun-sdk from a path, so both need the
			// source. The rust toolchain file is an input of the rust unit,
			// since it names the components to install. python and uv come
			// from the default pixi environment, so the uv units require no
			// tool unit.
			// Trimmed from pyproject.toml, uv.lock, pixi.toml, rust-toolchain,
			// and examples/python/dataloader at
			// Source: https://github.com/rerun-io/rerun/tree/7d0c09170b2b2870833df00c96f851e6347f27de
			name: "rerun",
			dir:  "rerun",
			want: []string{
				".:tool/rust 1.98.1 inputs=rust-toolchain",
				".:pixi/coverage inputs=pixi.toml pathDependent",
				".:pixi/cpp inputs=pixi.toml pathDependent",
				".:pixi/default inputs=pixi.toml pathDependent",
				".:uv inputs=.python-version,pyproject.toml,uv.lock(lock) needsSource pathDependent",
				"examples/python/dataloader:uv inputs=pyproject.toml,uv.lock(lock) needsSource pathDependent",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			units, err := Compute(t.Context(), os.DirFS("testdata/"+tt.dir))
			require.NoError(t, err)
			assert.Equal(t, tt.want, describeAll(units))

			for _, u := range units {
				require.NoError(t, u.Validate(), u.ID())
			}
		})
	}
}

func TestCompute(t *testing.T) {
	t.Parallel()

	t.Run("digests inputs, so only a changed input changes its digest", func(t *testing.T) {
		t.Parallel()

		fsys := fstest.MapFS{
			python.ProjectFile: {
				Data: []byte("[project]\nname = \"app\"\nrequires-python = \">=3.12\"\n"),
			},
			python.UVLockFile: {
				Data: []byte("version = 1\n"),
			},
			"main.py": {
				Data: []byte("print('hi')\n"),
			},
		}
		before, err := Compute(t.Context(), fsys)
		require.NoError(t, err)

		fsys["main.py"] = &fstest.MapFile{
			Data: []byte("print('bye')\n"),
		}
		sourceChanged, err := Compute(t.Context(), fsys)
		require.NoError(t, err)
		assert.Equal(t, before, sourceChanged)

		fsys[python.UVLockFile] = &fstest.MapFile{
			Data: []byte("version = 1\nrevision = 3\n"),
		}
		lockChanged, err := Compute(t.Context(), fsys)
		require.NoError(t, err)

		uv := func(units []Unit) Unit {
			i := slices.IndexFunc(units, func(u Unit) bool {
				return u.Kind == UnitKindUV
			})
			require.GreaterOrEqual(t, i, 0)

			return units[i]
		}
		assert.Regexp(t, `^sha256:[0-9a-f]{64}$`, uv(before).Inputs[python.UVLockFile])
		assert.NotEqual(t, uv(before).Inputs[python.UVLockFile], uv(lockChanged).Inputs[python.UVLockFile])
		assert.Equal(t, uv(before).Inputs[python.ProjectFile], uv(lockChanged).Inputs[python.ProjectFile])
	})

	t.Run("does not need the source of a virtual uv project from an index", func(t *testing.T) {
		t.Parallel()

		units, err := Compute(t.Context(), fstest.MapFS{
			python.ProjectFile: {
				Data: []byte("[project]\nname = \"app\"\ndependencies = [\"requests\"]\n\n[tool.uv]\npackage = false\n"),
			},
			python.UVLockFile: {
				Data: []byte("version = 1\n"),
			},
		})
		require.NoError(t, err)
		assert.Contains(t, describeAll(units), ".:uv inputs=pyproject.toml,uv.lock(lock) requires=.:tool/python,.:tool/uv")
	})

	t.Run("needs the source of a packaged uv project", func(t *testing.T) {
		t.Parallel()

		units, err := Compute(t.Context(), fstest.MapFS{
			python.ProjectFile: {
				Data: []byte(`[project]
name = "app"

[build-system]
requires = ["hatchling"]
build-backend = "hatchling.build"
`),
			},
			python.UVLockFile: {
				Data: []byte("version = 1\n"),
			},
		})
		require.NoError(t, err)
		assert.Contains(t, describeAll(units),
			".:uv inputs=pyproject.toml,uv.lock(lock) requires=.:tool/python,.:tool/uv needsSource pathDependent")
	})

	t.Run("plans an unlocked pnpm project without a lockfile", func(t *testing.T) {
		t.Parallel()

		units, err := Compute(t.Context(), fstest.MapFS{
			packagejson.JSONFile: {
				Data: []byte(`{"packageManager":"pnpm@12.4.1","engines":{"node":"24"}}`),
			},
			"pnpm-workspace.yaml": {
				Data: []byte("lockfile: false\n"),
			},
		})
		require.NoError(t, err)
		assert.Contains(t, describeAll(units),
			".:pnpm inputs=package.json,pnpm-workspace.yaml requires=.:tool/node,.:tool/pnpm")
	})

	t.Run("needs the source of a pnpm project with lifecycle scripts", func(t *testing.T) {
		t.Parallel()

		units, err := Compute(t.Context(), fstest.MapFS{
			packagejson.JSONFile: {
				Data: []byte(`{"packageManager":"pnpm@12.4.1","scripts":{"postinstall":"node scripts/patch.js"}}`),
			},
			"pnpm-lock.yaml": {
				Data: []byte("lockfileVersion: '9.0'\n"),
			},
		})
		require.NoError(t, err)
		assert.Contains(t, describeAll(units),
			".:pnpm inputs=package.json,pnpm-lock.yaml(lock) requires=.:tool/node,.:tool/pnpm needsSource")
	})

	t.Run("requires the tools of the nearest directory that has them", func(t *testing.T) {
		t.Parallel()

		units, err := Compute(t.Context(), fstest.MapFS{
			mise.ConfigFile: {
				Data: []byte("[tools]\nnode = \"24.11.0\"\npnpm = \"12.4.1\"\n"),
			},
			"apps/desktop/mise.toml": {
				Data: []byte("[tools]\nnode = \"22.12.0\"\n"),
			},
			"apps/desktop/pnpm-lock.yaml": {
				Data: []byte("lockfileVersion: '9.0'\n"),
			},
		})
		require.NoError(t, err)
		assert.Contains(t, describeAll(units),
			"apps/desktop:pnpm inputs=pnpm-lock.yaml(lock) requires=apps/desktop:tool/node,.:tool/pnpm")
	})

	t.Run("skips tools limited to other platforms", func(t *testing.T) {
		t.Parallel()

		fsys := fstest.MapFS{
			mise.ConfigFile: {
				Data: []byte("[tools]\nnode = \"24.11.0\"\nxcodegen = { version = \"2.45.4\", os = [\"macos\"] }\n"),
			},
		}

		linux, err := Compute(t.Context(), fsys)
		require.NoError(t, err)
		assert.Equal(t, []string{
			testNodeUnit,
		}, describeAll(linux))

		darwin, err := Compute(t.Context(), fsys, WithPlatform(envspec.PlatformSpec{
			OS:   envspec.OSDarwin,
			Arch: envspec.ArchARM64,
		}))
		require.NoError(t, err)
		assert.Equal(t, []string{
			testNodeUnit,
			".:tool/xcodegen 2.45.4",
		}, describeAll(darwin))
	})

	t.Run("scopes a tool mise resolves from a template to its project", func(t *testing.T) {
		t.Parallel()

		units, err := Compute(t.Context(), fstest.MapFS{
			mise.ConfigFile: {
				Data: []byte("[tools]\ngo = \"{{ exec(command='cat .go-version') }}\"\n"),
			},
			".go-version": {
				Data: []byte("1.26.0\n"),
			},
		})
		require.NoError(t, err)
		assert.Equal(t, []string{
			".:tool/go inputs=mise.toml projectScoped",
		}, describeAll(units))
	})

	t.Run("returns the units it planned with the errors of failed detectors", func(t *testing.T) {
		t.Parallel()

		units, err := Compute(t.Context(), fstest.MapFS{
			mise.ConfigFile: {
				Data: []byte("[tools]\nnode = \"24.11.0\"\n"),
			},
			"apps/api/pixi.toml": {
				Data: []byte("[workspace\n"),
			},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "apps/api")
		assert.Equal(t, []string{
			testNodeUnit,
		}, describeAll(units))
	})
}
