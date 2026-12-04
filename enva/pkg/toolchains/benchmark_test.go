package toolchains

import (
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/detect"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/golang"
)

// TestDetectBenchmarkRepositories runs detection on manifests trimmed from
// the public repositories of the repository detection benchmark, at the
// commits the benchmark measured, and checks both the results and the
// EnvSpec built from them.
const toolManagerMise = "toolManager mise"

func TestDetectBenchmarkRepositories(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		dir         string
		extraFiles  map[string]string
		wantResults []string
		wantSpec    []string
	}{
		{
			// A go version written as a mise template must not be copied as a
			// version or hide go.work, and idiomatic_version_file_enable_tools
			// lets mise read .nvmrc and package.json for node and pnpm only.
			// Trimmed from mise.toml, .nvmrc, package.json, go.work, go.mod at
			// Source: https://github.com/grafana/grafana/tree/4e3abda6d92834dfc20e8caadba527fa2dc0c77e
			name: "grafana",
			dir:  "grafana",
			// NOTICE: go.work and go.mod are not files under testdata because
			// Go tooling that walks the repository, such as controller-gen in
			// make manifests, loads a directory holding them as a module.
			extraFiles: map[string]string{
				golang.WorkFile: "go 1.27.4\n\nuse .\n",
				golang.ModFile:  "module github.com/grafana/grafana\n\ngo 1.27.4\n",
			},
			wantResults: []string{
				"toolManager mise (mise: mise.toml)",
				"tool go resolved at build (mise: mise.toml > tools > go)",
				"tool node resolved at build (mise: .nvmrc)",
				"tool pnpm resolved at build (mise: package.json)",
				"tool node@26.13.0 (node: .nvmrc)",
				"tool pnpm@12.25.1 (node: package.json > packageManager)",
				"tool go@1.27.4 (go: go.work > go)",
			},
			wantSpec: []string{
				toolManagerMise,
				"tool go@1.27.4",
				"tool node@26.13.0",
				"tool pnpm@12.25.1",
			},
		},
		{
			// mise [env] is read, with templates left as written.
			// Trimmed from mise.toml, mix.exs at
			// Source: https://github.com/supabase/realtime/tree/d9a1eccd22b720fd008bb969f46fa353942ca55a
			name: "supabase/realtime",
			dir:  "supabase-realtime",
			wantResults: []string{
				"toolManager mise (mise: mise.toml) env=[API_JWT_SECRET DASHBOARD_PASSWORD DASHBOARD_USER DB_ENC_KEY " +
					"METRICS_JWT_SECRET REGION TENANT TENANT_DUMP_IMAGES]",
				"tool elixir@1.19.7-otp-28 (mise: mise.toml > tools > elixir)",
				"tool erlang@28.5.0.9 (mise: mise.toml > tools > erlang)",
				"tool node@24 (mise: mise.toml > tools > node)",
				"tool npm:@supabase/pg-delta@1.0.0-alpha.61 (mise: mise.toml > tools > npm:@supabase/pg-delta)",
				"tool supabase@latest (mise: mise.toml > tools > supabase)",
				"tool elixir@1.19 (elixir: mix.exs > elixir)",
				"tool erlang@28 (elixir: mix.exs > elixir)",
			},
			wantSpec: []string{
				toolManagerMise,
				"tool elixir@1.19.7-otp-28",
				"tool erlang@28.5.0.9",
				"tool node@24",
				"tool npm:@supabase/pg-delta@1.0.0-alpha.61",
				"tool supabase@latest",
			},
		},
		{
			// A .tool-versions line keeps its fallback versions.
			// Trimmed from mise.toml, .tool-versions, .nvmrc, .ruby-version, package.json, Pipfile at
			// Source: https://github.com/gitlabhq/gitlabhq/tree/d7b9a6176ab4e279465ba3ee09922cde2b74de47
			name: "gitlabhq",
			dir:  "gitlabhq",
			wantResults: []string{
				"toolManager mise (mise: mise.toml) env=[USE_PRECOMPILED_RUBY]",
				"tool gitleaks@8.24.3 (mise: .tool-versions)",
				"tool node@22.23.1 (mise: .tool-versions)",
				"tool ruby@3.4.10 +3.3.11 (mise: .tool-versions)",
				"tool rust@1.89.0 (mise: .tool-versions)",
				"tool yarn@1.22.19 (mise: .tool-versions)",
				"tool markdownlint-cli2@0.23.2 (mise: .tool-versions)",
				"tool lychee@0.24.2 (mise: .tool-versions)",
				"tool vale@3.21.0 (mise: .tool-versions)",
				"tool node@22.23.1 (node: .nvmrc)",
				"tool yarn@1.22.22 (node: package.json > packageManager)",
				"tool python@3.9.6 (python: Pipfile > requires > python_version)",
				"tool pipenv@latest (python: Pipfile)",
				"tool ruby@3.4.10 (ruby: .ruby-version)",
			},
			wantSpec: []string{
				toolManagerMise,
				"tool gitleaks@8.24.3",
				"tool lychee@0.24.2",
				"tool markdownlint-cli2@0.23.2",
				"tool node@22.23.1",
				"tool pipenv@latest",
				"tool python@3.9.6",
				"tool ruby@3.4.10",
				"tool rust@1.89.0",
				"tool vale@3.21.0",
				"tool yarn@1.22.19",
			},
		},
		{
			// Every pixi environment is an overlay of its own. pixi.lock is
			// trimmed; the size bound is covered by the envspec tests.
			// Trimmed from pixi.toml, rust-toolchain.toml at
			// Source: https://github.com/prefix-dev/rattler-build/tree/8806a9b218647de0833e1ceb3af2846b04306595
			name: "rattler-build",
			dir:  "rattler-build",
			wantResults: []string{
				"overlay pixi (pixi: pixi.toml) lock=pixi.lock provides=[clang mold pytest rust-src sccache tbump]",
				"overlay pixi env=docs (pixi: pixi.toml) lock=pixi.lock provides=[mkdocstrings ruff]",
				"overlay pixi env=lint (pixi: pixi.toml) lock=pixi.lock " +
					"provides=[actionlint clang mold pytest ruff rust-src sccache]",
				"overlay pixi env=packaging (pixi: pixi.toml) lock=pixi.lock provides=[python tomlkit]",
				"tool rust@1.99.1 (rust: rust-toolchain.toml > toolchain > channel)",
			},
			wantSpec: []string{
				"overlay pixi lock=pixi.lock",
				"overlay pixi-docs env=docs lock=pixi.lock",
				"overlay pixi-lint env=lint lock=pixi.lock",
				"overlay pixi-packaging env=packaging lock=pixi.lock",
				"tool rust@1.99.1",
			},
		},
		{
			// A rust-toolchain file written in TOML is read as TOML, and the
			// tools the default pixi environment installs are not added again.
			// Trimmed from pixi.toml, rust-toolchain, .python-version, uv.lock, CMakeLists.txt at
			// Source: https://github.com/rerun-io/rerun/tree/7d0c09170b2b2870833df00c96f851e6347f27de
			name: "rerun",
			dir:  "rerun",
			wantResults: []string{
				"overlay pixi (pixi: pixi.toml) lock=pixi.lock provides=[cmake ninja node python ruff uv]",
				"overlay pixi env=coverage (pixi: pixi.toml) lock=pixi.lock " +
					"provides=[cargo-llvm-cov cmake ninja node python ruff uv]",
				"overlay pixi env=cpp (pixi: pixi.toml) lock=pixi.lock " +
					"provides=[c-compiler cmake cxx-compiler ninja node python ruff uv]",
				"tool python@3.11 (python: .python-version) ignored: provided by overlay pixi",
				"tool uv@latest (python: uv.lock) ignored: provided by overlay pixi",
				"tool rust@1.98.1 (rust: rust-toolchain > toolchain > channel)",
				"tool cmake@latest (cpp: CMakeLists.txt) ignored: provided by overlay pixi",
				"tool ninja@latest (cpp: CMakeLists.txt) ignored: provided by overlay pixi",
			},
			wantSpec: []string{
				"overlay pixi lock=pixi.lock",
				"overlay pixi-coverage env=coverage lock=pixi.lock",
				"overlay pixi-cpp env=cpp lock=pixi.lock",
				"tool rust@1.98.1",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			fsys := fstest.MapFS{}
			root := path.Join("testdata", "benchmark", tc.dir)
			err := fs.WalkDir(os.DirFS(root), ".", func(name string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return err
				}
				data, err := os.ReadFile(path.Join(root, name))
				fsys[name] = &fstest.MapFile{
					Data: data,
				}

				return err
			})
			require.NoError(t, err)
			for name, body := range tc.extraFiles {
				fsys[name] = &fstest.MapFile{
					Data: []byte(body),
				}
			}

			results, err := Detect(t.Context(), fsys)
			require.NoError(t, err)

			gotResults := make([]string, 0, len(results))
			for _, r := range results {
				gotResults = append(gotResults, describeResult(r))
			}
			assert.Equal(t, tc.wantResults, gotResults)

			spec, err := envspec.NewFromDetection(results)
			require.NoError(t, err)
			assert.Equal(t, tc.wantSpec, describeSpec(spec))
		})
	}
}

func describeResult(r detect.Result) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s", r.Group, r.Name)
	switch {
	case r.ResolvedAtBuild:
		b.WriteString(" resolved at build")
	case r.Version != "":
		fmt.Fprintf(&b, "@%s", r.Version)
	}
	for _, v := range r.ExtraVersions {
		fmt.Fprintf(&b, " +%s", v)
	}
	if r.EnvName != "" {
		fmt.Fprintf(&b, " env=%s", r.EnvName)
	}
	fmt.Fprintf(&b, " (%s: %s)", r.Detector, r.Source)
	if r.LockFile != "" {
		fmt.Fprintf(&b, " lock=%s", r.LockFile)
	}
	if len(r.Provides) > 0 {
		fmt.Fprintf(&b, " provides=%v", r.Provides)
	}
	if len(r.Env) > 0 {
		fmt.Fprintf(&b, " env=%v", slices.Sorted(maps.Keys(r.Env)))
	}
	if r.Ignored != "" {
		fmt.Fprintf(&b, " ignored: %s", r.Ignored)
	}

	return b.String()
}

func describeSpec(spec *envspec.EnvSpec) []string {
	var out []string
	for _, ov := range spec.Overlays {
		line := "overlay " + ov.Name
		if ov.EnvName != "" {
			line += " env=" + ov.EnvName
		}
		if ov.LockPath != "" {
			line += " lock=" + ov.LockPath
		}
		out = append(out, line)
	}
	if spec.UserSpace == nil {
		return out
	}
	if spec.UserSpace.ToolManager != "" {
		out = append(out, "toolManager "+string(spec.UserSpace.ToolManager))
	}
	for _, name := range slices.Sorted(maps.Keys(spec.UserSpace.Tools)) {
		out = append(out, "tool "+name+"@"+spec.UserSpace.Tools[name])
	}

	return out
}
