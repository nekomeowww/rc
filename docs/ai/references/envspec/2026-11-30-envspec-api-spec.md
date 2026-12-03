# EnvSpec v1 — Canonical Schema & Consumer Contract

> Status: Proposed (2026-11-30)
> Migration notice (2026-12-02): the BuildKit builder described here was replaced by building in place in the device sandbox; see [In-sandbox setup capture](2026-12-02-in-sandbox-setup-capture-design.md) and [ADR-0014](../../../adr/0014-build-envspecs-with-workspace-setup-jobs.md). This note is kept as historical evidence.
> Path notice (2026-12-03): `pkg/envspec`, `pkg/envbuilder`, and `pkg/fslayer` moved to the `envbuild/` module (`envbuild/pkg/envspec`, `envbuild/pkg/builder` split into `builder`/`feature`/`registry`/`report`, `envbuild/pkg/fslayer`), and `rc-kube envbuild` became the `envbuild` binary.
> Rename notice (2026-12-03): envbuild was renamed enva on 2026-12-03 (module `enva/`, binary `enva`, image `images/enva`).
> Rename notice (2026-12-03): the EnvSpec `bake` section is now `system` (`BakeSpec` is `SystemSpec`, `BakeLayer` is `SystemLayer`), and `buildKey` hashes the `system` key.
> Related: [EnvSpec Architecture Design](2026-11-30-envspec-architecture-design.md), [ImageVolume, Nix & BuildKit Evidence](2026-11-30-imagevolume-and-buildkit-evidence.md)

## 1. Canonical Go Types (`pkg/envspec`)

```go
package envspec

const SchemaVersionV1 = "envspec/v1"

// EnvSpec is a strictly single-container, deterministic filesystem + process-env recipe.
type EnvSpec struct {
	SchemaVersion string       `json:"schemaVersion" yaml:"schemaVersion"` // "envspec/v1"
	Platform      PlatformSpec `json:"platform" yaml:"platform"`
	Base          BaseSpec     `json:"base" yaml:"base"`
	Bake          *BakeSpec    `json:"bake,omitempty" yaml:"bake,omitempty"`
	Overlays      []OverlayRef `json:"overlays,omitempty" yaml:"overlays,omitempty"`
	UserSpace     *UserSpec    `json:"userSpace,omitempty" yaml:"userSpace,omitempty"`
	Runtime       RuntimeSpec  `json:"runtime,omitempty" yaml:"runtime,omitempty"`
}

type PlatformSpec struct {
	OS            string `json:"os" yaml:"os"`                                         // linux | windows | darwin
	Arch          string `json:"arch" yaml:"arch"`                                     // amd64 | arm64
	Libc          string `json:"libc,omitempty" yaml:"libc,omitempty"`                 // e.g. "glibc-2.39"
	CUDADriverMin string `json:"cudaDriverMin,omitempty" yaml:"cudaDriverMin,omitempty"` // e.g. "13.0"
}

type BaseSpec struct {
	Preset string `json:"preset,omitempty" yaml:"preset,omitempty"` // catalog preset name
	Image  string `json:"image,omitempty" yaml:"image,omitempty"`   // explicit OCI ref/digest
}

type BakeSpec struct {
	PackageManager string              `json:"packageManager,omitempty" yaml:"packageManager,omitempty"` // auto | apt | apk | dnf | pacman
	Packages       []string            `json:"packages,omitempty" yaml:"packages,omitempty"`
	Layers         []BakeLayer         `json:"layers,omitempty" yaml:"layers,omitempty"`         // ordered: feature or run
	Dockerfile     *DockerfileSource   `json:"dockerfile,omitempty" yaml:"dockerfile,omitempty"` // Tier-2 ephemeral builder only
	Env            map[string]EnvValue `json:"env,omitempty" yaml:"env,omitempty"`               // literal -> build env/ARG; secret -> BuildKit --secret
}

type BakeLayer struct {
	Name    string               `json:"name,omitempty" yaml:"name,omitempty"`
	Feature *DevContainerFeature `json:"feature,omitempty" yaml:"feature,omitempty"`
	Run     string               `json:"run,omitempty" yaml:"run,omitempty"`
	Env     map[string]EnvValue  `json:"env,omitempty" yaml:"env,omitempty"`
}

type DevContainerFeature struct {
	Ref  string                 `json:"ref" yaml:"ref"`
	With map[string]OptionValue `json:"with,omitempty" yaml:"with,omitempty"` // string | bool | int64 (no floats)
}

type OverlayRef struct {
	Name      string `json:"name" yaml:"name"`
	Kind      string `json:"kind" yaml:"kind"` // oci | pixi | proto | nix | weights
	Ref       string `json:"ref,omitempty" yaml:"ref,omitempty"`
	LockPath  string `json:"lockPath,omitempty" yaml:"lockPath,omitempty"`
	EnvName   string `json:"envName,omitempty" yaml:"envName,omitempty"`
	MountPath string `json:"mountPath,omitempty" yaml:"mountPath,omitempty"` // default /opt/rc/setups/<name>
	Default   bool   `json:"default,omitempty" yaml:"default,omitempty"`     // activates into global PATH/CONDA_PREFIX
}

type UserSpec struct {
	ToolManager string            `json:"toolManager,omitempty" yaml:"toolManager,omitempty"` // auto (default mise) | mise | proto
	Tools       map[string]string `json:"tools,omitempty" yaml:"tools,omitempty"`
	Dotfiles    *DotfilesSpec     `json:"dotfiles,omitempty" yaml:"dotfiles,omitempty"`
	Files       []InlineFile      `json:"files,omitempty" yaml:"files,omitempty"`
	Setup       []LifecycleStep   `json:"setup,omitempty" yaml:"setup,omitempty"`
	Maintenance []LifecycleStep   `json:"maintenance,omitempty" yaml:"maintenance,omitempty"`
}

type DotfilesSpec struct {
	Repository     string `json:"repository" yaml:"repository"`
	Ref            string `json:"ref,omitempty" yaml:"ref,omitempty"`
	TargetPath     string `json:"targetPath,omitempty" yaml:"targetPath,omitempty"`         // default ~/dotfiles
	InstallCommand string `json:"installCommand,omitempty" yaml:"installCommand,omitempty"` // auto-detect install.sh/bootstrap.sh if empty
	SecretRef      string `json:"secretRef,omitempty" yaml:"secretRef,omitempty"`
}

type InlineFile struct {
	Path      string `json:"path" yaml:"path"`                               // ~/* or /workspace/* only (no ..)
	Content   string `json:"content" yaml:"content"`                         // non-sensitive config content
	Mode      string `json:"mode,omitempty" yaml:"mode,omitempty"`           // default "0644"
	Overwrite bool   `json:"overwrite,omitempty" yaml:"overwrite,omitempty"` // default false
}

type EnvValueType string

const (
	EnvValueTypeLiteral EnvValueType = "literal"
	EnvValueTypeSecret  EnvValueType = "secret"
)

// EnvValue unifies literal env vars and secret references with UI metadata.
// Label is UI-only and excluded from buildKey and contentHash.
type EnvValue struct {
	Type  EnvValueType `json:"type" yaml:"type"`                       // "literal" | "secret"
	Label string       `json:"label,omitempty" yaml:"label,omitempty"`
	Value string       `json:"value" yaml:"value"`                     // literal string or secret ref ID
}

type LifecycleStep struct {
	Name    string              `json:"name,omitempty" yaml:"name,omitempty"`
	Workdir string              `json:"workdir,omitempty" yaml:"workdir,omitempty"`
	Timeout string              `json:"timeout,omitempty" yaml:"timeout,omitempty"` // default "10m"
	Env     map[string]EnvValue `json:"env,omitempty" yaml:"env,omitempty"`
	Run     string              `json:"run" yaml:"run"`
}

type RuntimeSpec struct {
	Workdir     string              `json:"workdir,omitempty" yaml:"workdir,omitempty"` // default "/workspace"
	Env         map[string]EnvValue `json:"env,omitempty" yaml:"env,omitempty"`
	PathPrepend []string            `json:"pathPrepend,omitempty" yaml:"pathPrepend,omitempty"`
	ShellHook   string              `json:"shellHook,omitempty" yaml:"shellHook,omitempty"`
}
```

## 2. Compiler Target & Immutable Output (`ResolvedEnv`)

- **`CompileTarget`**: `{ OS, Arch, Flatten bool, LockMode ("floating" | "frozen") }`.
- **`buildKey`**: `SHA256("envspec.build.v1:" + JCS(platform, baseDigest, bake, overlays, builderVersion))` — deduplicates OCI builds; unaffected by `EnvValue.Label`, `UserSpace`, or `Runtime`.
- **`contentHash`**: `SHA256("envspec.content.v1:" + JCS(buildKey, userSpace, runtime))` (excluding `EnvValue.Label` and plaintext secret bytes) — deterministic execution identity for benchmarks and frozen GPU jobs.
- **`ResolvedEnv`**: `{ BuildKey, ContentHash, Image (@sha256:...), Overlays[] { Name, Image, MountPath, SubPath, Default, Activation { PathPrepend, Env, JupyterPath, ShellHookPath } }, Flattened, Runtime }`.

## 3. Consumer Integration Profiles

| Integration Profile | `Flatten` | `LockMode` | Consumed Fields | Kept Outside `EnvSpec` |
| --- | --- | --- | --- | --- |
| **Managed Devbox Control Plane** | `false` on Linux K8s (V2); `true` on V1/Win/Mac | `floating` | Full `base`, `bake`, `overlays`, `userSpace`, `runtime` + separate write-only `SecretService` | Pod scheduling (`SetupPodConfig`), tenant quotas, KMS secret storage, billing, registry GC |
| **External GPU Batch Operator** | Always `true` | `frozen` | `resolved.Image`, `resolved.ContentHash`, `resolved.Runtime.{Workdir,Env}`, `platform.cudaDriverMin` | Provider accounts/templates, GPU SKUs, `resourceSelector`, PVC data staging |
| **Benchmark & RL Orchestrator** | `false` on K8s; `true` on external clouds | `frozen` | Per-role `EnvSpec` (`main`, `verifier`), `resolved.ContentHash`, `resolved.Image`, `resolved.Overlays[]` | Multi-service `compose`, `mcp_servers`, `network.mode`, multi-node DRA/RDMA topology, sample overrides |

## 4. Build, Nix Closure & Registry Caching Mechanics

1. **Fast Bake (BuildKit LLB):** Pre-build `HEAD` check on `bk-<buildKey>` short-circuits cache hits in 0s; persistent NVMe cache mounts (`apt`, `rattler`/`pixi`, `uv`); `llb.Local` `rw` bind-mounts for pre-fetched Dev Container Features; `compression=zstd` + `--export-cache type=registry,mode=max`.
2. **Layered Nix Closure (`nix2container` pattern):** `nix build` inside `ghcr.io/nixos/nix` with persistent `/nix/store` cache mount + binary substituter produces `pkgs.buildEnv` (`/nix/store/<hash>-rc-env`, bundling `pkgs.cacert`). Store paths (`nix-store -qR`) are exported to `llb.Scratch()` bucketed into multiple OCI layers by reuse frequency so shared layers (`glibc`, `openssl`, `python`) deduplicate across tenants and benchmark matrices while each Pod mounts one `/nix/store` `ImageVolume`.
3. **Reference-Retained Registry Cache:** `EnvSpec` is the source of truth; registry artifacts are reconstructible caches. Expire `cache/*` via native registry lifecycle (14d), and GC `envs/*`/`setups/*` only when zero active or suspended `Workspace.Status.RuntimeImage` references remain and idle >30d (preserving ADR-0011 offline transcripts).
