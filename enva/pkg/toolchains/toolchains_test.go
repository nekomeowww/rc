package toolchains

import (
	"errors"
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/detect"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/bun"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/cpp"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/deno"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/dotnet"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/elixir"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/gleam"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/golang"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/java"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/mise"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/node"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/packagejson"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/php"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/pixi"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/proto"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/python"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/ruby"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/rust"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/zig"
)

func TestDetectors(t *testing.T) {
	t.Parallel()

	t.Run("registers every toolchain once in precedence order", func(t *testing.T) {
		t.Parallel()

		reg, err := detect.NewRegistry(Detectors()...)
		require.NoError(t, err)

		names := make([]string, 0, len(reg.Detectors()))
		for _, d := range reg.Detectors() {
			names = append(names, d.Name())
		}

		assert.Equal(t, []string{
			pixi.Name,
			proto.Name,
			mise.Name,
			node.Name,
			bun.Name,
			deno.Name,
			golang.Name,
			python.Name,
			ruby.Name,
			rust.Name,
			java.Name,
			php.Name,
			elixir.Name,
			gleam.Name,
			dotnet.Name,
			zig.Name,
			cpp.Name,
		}, names)
	})
}

func TestDetect(t *testing.T) {
	t.Parallel()

	t.Run("runs every detector over a polyglot repository", func(t *testing.T) {
		t.Parallel()

		results, err := Detect(t.Context(), fstest.MapFS{
			"pixi.toml": &fstest.MapFile{
				Data: []byte("[workspace]\n"),
			},
			"mise.toml": &fstest.MapFile{
				Data: []byte("[tools]\nnode = \"20\"\n"),
			},
			"package.json": &fstest.MapFile{
				Data: []byte(`{"engines":{"node":"22"},"packageManager":"pnpm@10.4.1"}`),
			},
			"go.mod": &fstest.MapFile{
				Data: []byte("module example.com/demo\n\ngo 1.26.0\n"),
			},
			"pyproject.toml": &fstest.MapFile{
				Data: []byte("[project]\nrequires-python = \">=3.12\"\n\n[tool.uv]\n"),
			},
			"Cargo.toml": &fstest.MapFile{
				Data: []byte("[package]\nrust-version = \"1.86\"\n"),
			},
		})
		require.NoError(t, err)

		type key struct {
			Detector string
			Group    detect.Group
			Name     string
			Version  string
		}

		got := make([]key, 0, len(results))
		for _, r := range results {
			got = append(got, key{
				Detector: r.Detector,
				Group:    r.Group,
				Name:     r.Name,
				Version:  r.Version,
			})
		}

		assert.Equal(t, []key{
			{
				Detector: pixi.Name,
				Group:    detect.GroupOverlay,
				Name:     pixi.Name,
			},
			{
				Detector: mise.Name,
				Group:    detect.GroupToolManager,
				Name:     mise.Name,
			},
			{
				Detector: mise.Name,
				Group:    detect.GroupTool,
				Name:     node.Name,
				Version:  "20",
			},
			{
				Detector: node.Name,
				Group:    detect.GroupTool,
				Name:     node.Name,
				Version:  "22",
			},
			{
				Detector: node.Name,
				Group:    detect.GroupTool,
				Name:     node.PNPMName,
				Version:  "10.4.1",
			},
			{
				Detector: golang.Name,
				Group:    detect.GroupTool,
				Name:     golang.Name,
				Version:  "1.26.0",
			},
			{
				Detector: python.Name,
				Group:    detect.GroupTool,
				Name:     python.Name,
				Version:  "3.12",
			},
			{
				Detector: python.Name,
				Group:    detect.GroupTool,
				Name:     python.UVName,
				Version:  "latest",
			},
			{
				Detector: rust.Name,
				Group:    detect.GroupTool,
				Name:     rust.Name,
				Version:  "1.86",
			},
		}, got)
	})

	t.Run("keeps the other detectors when one manifest is malformed", func(t *testing.T) {
		t.Parallel()

		results, err := Detect(t.Context(), fstest.MapFS{
			"mise.toml": &fstest.MapFile{
				Data: []byte("[tools\n"),
			},
			"go.mod": &fstest.MapFile{
				Data: []byte("module example.com/demo\n\ngo 1.26.0\n"),
			},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), `detector "mise"`)
		require.Len(t, results, 1)
		assert.Equal(t, "go", results[0].Name)
	})

	t.Run("reports an unreadable manifest without stopping", func(t *testing.T) {
		t.Parallel()

		errDenied := errors.New("permission denied")
		results, err := Detect(t.Context(), deniedFS{
			name: "package.json",
			err:  errDenied,
		})
		require.ErrorIs(t, err, errDenied)
		assert.Empty(t, results)
	})
}

// deniedFS fails to stat one file and reports every other file as missing.
type deniedFS struct {
	name string
	err  error
}

func (f deniedFS) Open(name string) (fs.File, error) {
	err := fs.ErrNotExist
	if name == f.name {
		err = f.err
	}

	return nil, &fs.PathError{
		Op:   "open",
		Path: name,
		Err:  err,
	}
}

func TestDetectNestedProjects(t *testing.T) {
	t.Parallel()

	const (
		pixiManifest = "[workspace]\n"
		miseConfig   = "[tools]\nnode = \"24\"\n"
	)

	file := func(body string) *fstest.MapFile {
		return &fstest.MapFile{
			Data: []byte(body),
		}
	}

	results, err := Detect(t.Context(), fstest.MapFS{
		pixi.ManifestFile:                         file(pixiManifest),
		"apps/web/" + mise.ConfigFile:             file(miseConfig),
		"apps/web/" + packagejson.JSONFile:        file(`{"engines":{"node":"22"}}`),
		"crates/ports/nltk/" + pixi.ManifestFile:  file(pixiManifest),
		"a/b/c/d/e/" + mise.ConfigFile:            file(miseConfig),
		"node_modules/dep/" + mise.ConfigFile:     file(miseConfig),
		"vendor/dep/" + pixi.ManifestFile:         file(pixiManifest),
		".github/actions/" + mise.ConfigFile:      file(miseConfig),
		"target/debug/" + pixi.ManifestFile:       file(pixiManifest),
		"crates/ports/nltk/src/" + golang.ModFile: file("module example.com/nltk\n"),
	})
	require.NoError(t, err)

	type key struct {
		Dir   string
		Group detect.Group
		Name  string
	}

	got := make([]key, 0, len(results))
	for _, r := range results {
		got = append(got, key{
			Dir:   r.Dir,
			Group: r.Group,
			Name:  r.Name,
		})
	}

	assert.Equal(t, []key{
		{
			Group: detect.GroupOverlay,
			Name:  pixi.Name,
		},
		{
			Dir:   "apps/web",
			Group: detect.GroupToolManager,
			Name:  mise.Name,
		},
		{
			Dir:   "apps/web",
			Group: detect.GroupTool,
			Name:  node.Name,
		},
		{
			Dir:   "crates/ports/nltk",
			Group: detect.GroupOverlay,
			Name:  pixi.Name,
		},
	}, got, "nested projects keep their directory, too deep and vendored ones are skipped")

	spec, err := envspec.NewFromDetection(results)
	require.NoError(t, err)
	assert.Len(t, spec.Overlays, 1, "nested projects stay out of the root EnvSpec")
	assert.Nil(t, spec.UserSpace)
}
