# Repository detection benchmark

This note measures how well rc's repository detection turns real repositories into an EnvSpec, and how long the detected tool managers take to install. It covers ten public repositories that declare their toolchain with mise, `.tool-versions`, or pixi. It feeds the gap list and e2e fixture choice for the next detection slice, and backs the detection ideas in the [environment landscape note](2026-12-05-environment-landscape-research-note.md).

## Method

**Machine.** An Apple Silicon laptop running macOS, with several repositories installing in parallel. Timings are rough: they include network downloads, and parallel streams compete for CPU and bandwidth.

**Tools.**

| Tool | Version |
| --- | --- |
| rc detection | `enva/pkg/toolchains` and `enva/pkg/envspec` at rc `main` commit `c2cdc9525c67e72feee9b7d8e0756b80e845efb3` |
| Go | 1.27.4 |
| mise | 2026.7.13 (macos-arm64) |
| pixi | 0.86.0 |

**Detection.** A small Go program calls `toolchains.Detect(ctx, os.DirFS(dir))` for each checkout, prints every result (group, name, detector, version, source file, lockfile), and then calls `envspec.NewFromDetection(results)` and prints the EnvSpec or its validation error:

```go
results, err := toolchains.Detect(context.Background(), os.DirFS(dir))
// print results ...
spec, err := envspec.NewFromDetection(results)
// print spec as YAML, or the validation error
```

Each EnvSpec was compared by hand against the repository's own manifests. A repository is rated:

- **full**: the EnvSpec carries every tool, version, and setting the manifests declare that affect the environment.
- **partial**: the EnvSpec is valid and its tools are right, but settings, variables, tasks, or extra versions are lost.
- **broken**: the EnvSpec is valid but carries a wrong value.
- **none**: no EnvSpec is produced.

**Install timing.** Install time measures the tool manager on the repository's own manifests, not a build from the EnvSpec. Each repository ran with a fresh, empty home and caches, a 600-second timeout, and the command:

```bash
export HOME="$(mktemp -d)"   # also fresh MISE_DATA_DIR, MISE_CACHE_DIR, PIXI_CACHE_DIR, RATTLER_CACHE_DIR
export MISE_YES=1 MISE_TRUSTED_CONFIG_PATHS="$PWD"
time mise install                                   # mise repositories
time pixi install --locked                          # pixi repositories with pixi.lock
time pixi install                                   # pixi repositories without a lock
```

Installs ran on macOS arm64. The EnvSpec targets linux/amd64, so prebuilt-binary availability, and therefore install time, can differ inside a Workspace.

**Reproducing.** Clone each repository at the commit below, run the detection program against the checkouts, then run the install command in each checkout.

## Results

| Repository | Commit | Manifests | Detection | Install | Notes |
| --- | --- | --- | --- | --- | --- |
| [plausible/analytics](https://github.com/plausible/analytics) | `53c6ce3` | `.tool-versions`, `mix.exs` | full | mise, 19 s | `mix.exs` minimums lose to `.tool-versions`, as intended |
| [ash-project/ash](https://github.com/ash-project/ash) | `1339b3a` | `.tool-versions`, `mix.exs` | full | mise, 20 s | |
| [honojs/hono](https://github.com/honojs/hono) | `717dc17` | `.tool-versions`, `package.json`, `bunfig.toml` | full | mise, 9 s | `engines.node` 16 and `bun latest` lose to `.tool-versions` |
| [gitlabhq/gitlabhq](https://github.com/gitlabhq/gitlabhq) | `d7b9a61` | `mise.toml`, `.tool-versions`, `.nvmrc`, `.ruby-version`, `Pipfile` | partial | mise, failed after 442 s | `.tool-versions` lists `ruby 3.4.10 3.3.11`; the second (fallback) version is dropped. `mise.toml` `[plugins]` (a custom Ruby plugin) and `[env]` (`USE_PRECOMPILED_RUBY`) are ignored. The plugin had no prebuilt Ruby 3.3.11 for macOS arm64, fell back to a source build, and failed |
| [rubygems/rubygems.org](https://github.com/rubygems/rubygems.org) | `befbc0c` | `mise.toml`, `.ruby-version` | partial | mise, failed after 391 s | Ruby version is right; `[tasks]` are ignored. Ruby compiled from source and failed because the `psych` extension could not be configured, likely a missing libyaml on the host |
| [supabase/realtime](https://github.com/supabase/realtime) | `d9a1ecc` | `mise.toml`, `mix.exs` | partial | mise, 19 s | Tools are right; 10 `[env]` variables (one a mise template) and more than 20 tasks are ignored |
| [pydata/xarray](https://github.com/pydata/xarray) | `3539ba4` | `pixi.toml` (no lock), `pyproject.toml` | partial | pixi, 153 s | No lockfile, so install solves and builds the local package. The overlay holds only `pixi.toml`, but the manifest depends on the repository itself (`path = "."`), so a build from the EnvSpec lacks the source. Python 3.12 is also added from `requires-python` though pixi provides Python |
| [grafana/grafana](https://github.com/grafana/grafana) | `4e3abda` | `mise.toml`, `.nvmrc`, `package.json`, `go.work` | broken | mise, 16 s | `mise.toml` sets `go` to a template, `{{ exec(command="awk … go.mod") }}`; detection copies the template text as the Go version and it wins over `go.work` (`go 1.27.4`). mise itself evaluates the template, so the install succeeds |
| [prefix-dev/rattler-build](https://github.com/prefix-dev/rattler-build) | `8806a9b` | `pixi.toml`, `pixi.lock`, `rust-toolchain.toml` | none | pixi `--locked`, 21 s | `pixi.lock` is 475,557 bytes; overlay files total 485,540 bytes, over `MaxOverlayFilesBytes` (196,608), so the EnvSpec is rejected. Rust is also added from `rust-toolchain.toml` though pixi provides it |
| [rerun-io/rerun](https://github.com/rerun-io/rerun) | `7d0c091` | `pixi.toml`, `pixi.lock`, `rust-toolchain`, `.python-version`, `uv.lock`, `CMakeLists.txt` | none | pixi `--locked`, 42 s | `pixi.lock` is 944,521 bytes (overlay files 987,634), so the EnvSpec is rejected. `rust-toolchain` is in TOML form, but is read as a plain channel file, giving the version `[toolchain]`. Python, uv, Rust, CMake, and Ninja are added by language detectors alongside pixi |

Totals: 3 full, 4 partial, 1 broken, 2 none.

## Gaps

Ordered by how many repositories each affects.

| Gap | Repositories | Detail |
| --- | --- | --- |
| Tool-manager tasks ignored | 6 of 10 | mise `[tasks]` and pixi tasks are not carried into the EnvSpec |
| Environment variables dropped | 5 of 10 | Variables the manifests declare, such as mise `[env]`, are lost |
| pixi overlay lacks repository source | 3 of 3 pixi | The overlay carries only `pixi.toml` and `pixi.lock`; editable or path dependencies on the repository cannot build |
| pixi environments and features collapsed | 3 of 3 pixi | Only the default environment is represented |
| Language detectors duplicate tools pixi provides | 3 of 3 pixi | Python, Rust, CMake, Ninja, or uv are added as separate tools next to the pixi overlay |
| mise templates, `idiomatic_version_file_enable_tools`, `[plugins]` | 3 | Templates are copied as literal versions, the idiomatic-file setting is not consulted, and custom plugins are not recorded |
| Large lockfile rejects the EnvSpec | 2 of 3 pixi | Real `pixi.lock` files of 475 KB and 944 KB exceed the 192 KiB inline bound per overlay |
| `.tool-versions` fallback versions dropped | 1 | Only the first version on a line is kept |
| TOML `rust-toolchain` misread | 1 | A `rust-toolchain` file without the `.toml` suffix can hold TOML |

Install cost by kind:

| Kind | Time on this machine |
| --- | --- |
| mise, prebuilt tool binaries | 10–20 s |
| mise, Ruby compiled from source | 6–7 min, failed in both cases |
| pixi, locked | 20–45 s |
| pixi, unlocked solve plus local package build | about 2.5 min |

## Recommended e2e set

These repositories cover each gap class with the fewest installs. Pin them by full commit.

| Repository | Commit | Covers |
| --- | --- | --- |
| plausible/analytics | `53c6ce3c476ad5816f1579106b27df4307680ee9` | Baseline: `.tool-versions` with Erlang, Elixir, and Node, precompiled install |
| honojs/hono | `717dc17cb80bff270ddc557614fe3c3e1b916a1f` | Precedence between `.tool-versions`, `package.json`, and `bunfig.toml`; fastest install |
| supabase/realtime | `d9a1eccd22b720fd008bb969f46fa353942ca55a` | mise `[env]` (including a template) and many `[tasks]` |
| grafana/grafana | `4e3abda6d92834dfc20e8caadba527fa2dc0c77e` | mise template versions, `idiomatic_version_file_enable_tools`, `go.work` |
| prefix-dev/rattler-build | `8806a9b218647de0833e1ceb3af2846b04306595` | Large `pixi.lock`, pixi tasks and environments, duplicate Rust |
| rerun-io/rerun (optional) | `7d0c09170b2b2870833df00c96f851e6347f27de` | Very large `pixi.lock`, TOML `rust-toolchain`, mixed pixi and uv |

The Ruby repositories are left out: their source builds take minutes and fail on host libraries, which tests the host more than detection.
