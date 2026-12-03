# Spec 1: rc Core — Environment Spec IR, Lifecycle Isolation & Unified Runtime Activation

> Status: Ready for Implementation (`ready-for-agent`)
> Path notice (2026-12-03): `pkg/envspec`, `pkg/envbuilder`, and `pkg/fslayer` moved to the `envbuild/` module (`envbuild/pkg/envspec`, `envbuild/pkg/builder` split into `builder`/`feature`/`registry`/`report`, `envbuild/pkg/fslayer`), and `rc-kube envbuild` became the `envbuild` binary.
> Rename notice (2026-12-03): envbuild was renamed enva on 2026-12-03 (module `enva/`, binary `enva`, image `images/enva`).
> Rename notice (2026-12-03): the EnvSpec `bake` section is now `system` (`BakeSpec` is `SystemSpec`, `BakeLayer` is `SystemLayer`), and `buildKey` hashes the `system` key.
> Target Repository: `rc`
> Dependencies: None (Foundation for Spec 2)
> Related: [Terms and Concepts](../../../TERMS_AND_CONCEPTS.md), [ADR-0004](../../../adr/0004-compose-workspaces-from-environments-and-setups.md), [ADR-0010](../../../adr/0010-inject-rc-kube-from-the-controller.md), [ADR-0014](../../../adr/0014-build-envspecs-with-workspace-setup-jobs.md), [EnvSpec API Spec](2026-11-30-envspec-api-spec.md)

## Problem Statement

Users and control planes provisioning `rc` Workspaces currently have no canonical, portable way to describe a single-container development environment—combining a base Runner Image, system mutations, read-only Workspace Setup overlays, writable user-space tools/dotfiles/files, and runtime process environment—without hand-writing fragile imperative shell scripts or baking monolithic images per project.

At the runtime layer, `Workspace` lifecycle initialization actions (`WorkspaceLifecycleAction`) cannot attach step-scoped environment variables, Secrets, ConfigMaps, custom images, timeouts, or resource limits, which forces bootstrap credentials either to be omitted or to leak into the long-lived `runtime` container. Furthermore, `Workspace.Spec.Env` is currently applied only to `WorkspaceExec` and resident `services`, leaving Data Plane entrypoints (`execd`, `envd`) and SSH interactive shells without workspace environment variables or essential non-root baseline variables (`USER`, `LOGNAME`, writable cache paths), causing tools like `TorchInductor`, `pip`, and `pixi` to crash or fail with read-only filesystem errors.

## Solution

Introduce a self-contained, zero-Kubernetes `pkg/envspec` package defining the canonical `EnvSpec v1` and `ResolvedEnv` intermediate representation, deterministic RFC 8785 JCS hashing (`buildKey` and `contentHash`), JSON Schema export, `.devcontainer/devcontainer.json` compilation, and repository auto-detection.

In parallel, extend `rc`'s generic `Workspace` runtime primitives without embedding `EnvSpec` into `WorkspaceSpec`: enrich `WorkspaceLifecycleAction` with per-step isolation fields (`name`, `timeout`, `image`, `env`, `secretRefs`, `configMapRefs`, `resources`) so initialization secrets never enter the `runtime` container; add `rc-kube setup apply` to idempotently materialize writable `UserSpace` state (`mise`/`proto` tools, dotfiles, inline files) onto `/home/agent`; and unify process environment activation (`00-merged.env` and `10-hooks.sh`) across `WorkspaceExec`, `execd`, `envd`, SSH, and interactive shells along with non-root baseline variables.

## User Stories

1. As a platform developer, I want a zero-Kubernetes `pkg/envspec` Go package defining `EnvSpec` (`envspec/v1`) and `ResolvedEnv`, so that CLI tools, controllers, and external control planes share one canonical schema without pulling in Kubernetes client dependencies.
2. As an environment author, I want `pkg/envspec` to validate `EnvSpec` YAML and JSON strictly (rejecting unknown schema versions, invalid inline file paths containing `..` or outside `~/*` and `/workspace/*`, invalid `EnvValue` types, and V1-disallowed `Bake.Dockerfile`), so that misconfigurations fail fast before any build or Pod launch.
3. As a UI builder, I want `pkg/envspec` to export a canonical JSON Schema for `EnvSpec v1`, so that web forms, editors, and CLIs can validate and render environment configurations automatically.
4. As a build system, I want deterministic RFC 8785 JCS hashing for `buildKey` (covering `platform`, `baseDigest`, `bake`, `overlays`, and `builderVersion`, excluding `EnvValue.Label`, `userSpace`, and `runtime`), so that identical OCI image recipes deduplicate reliably across tenants and rebuilds.
5. As a benchmark or GPU workload operator, I want a deterministic `contentHash` (covering `buildKey`, `userSpace`, and `runtime`, excluding UI `Label` and plaintext secret bytes), so that execution provenance is reproducible without leaking secrets.
6. As a developer with an existing project, I want `pkg/envspec` to compile `.devcontainer/devcontainer.json` (JSONC comments, base image, features, remoteEnv, postCreateCommand) into a valid `EnvSpec v1`, so that I can reuse standard Dev Container configurations.
7. As a developer onboarding a new repository, I want `pkg/envspec` to auto-detect common project manifests (`pixi.toml`, `mise.toml`, `package.json`, `go.mod`, `pyproject.toml`) and synthesize a sensible `EnvSpec v1`, so that I get a working environment with minimal manual authoring.
8. As a security-conscious operator, I want `EnvValue` to distinguish `"literal"` from `"secret"` references across build, init-step, and runtime lanes while excluding UI-only `Label` from hashes, so that secret values are never stored inside `EnvSpec` documents or OCI metadata.
9. As a Workspace controller user, I want each `WorkspaceLifecycleAction` in `spec.lifecycle.initialize` to support `name`, `runPolicy` (`Always` default | `Once`), `workingDirectory`, `timeout`, `image`, `env` (including `secretKeyRef` and `configMapKeyRef`), `secretRefs`, `configMapRefs`, and `resources`, so that multi-step initialization can run with least privilege, bounded execution time, and explicit run-once vs. every-wake semantics.
10. As a Workspace user whose device suspends and wakes repeatedly, I want `UserSpace.Setup` steps (mapped to `runPolicy: Once`) to execute only once per step content hash (persisted on `/home/agent`) while `UserSpace.Maintenance` steps (mapped to `runPolicy: Always`) run on every Pod start / `Suspend -> Wake`, so that one-time setup scripts never re-run unnecessarily on wake while maintenance steps always refresh state.
10. As a security engineer, I want Secrets and ConfigMaps attached to a `WorkspaceLifecycleAction` step to be mounted exclusively on that step's `rc-initialize-N` initContainer and never on sibling initContainers or the main `runtime` container, so that bootstrap tokens (such as dotfiles or package registry credentials) cannot be read by runtime agents.
11. As a Workspace operator, I want `Workspace` reconciliation to validate existence of step-level `secretRefs`, `configMapRefs`, and `env[].valueFrom` references before Pod creation and include step specs in the Workspace topology hash, so that missing dependencies surface clear status conditions and spec updates trigger safe reconciliation.
12. As a Workspace initializer, I want `rc-kube lifecycle` to enforce each `WorkspaceLifecycleAction`'s `timeout` (defaulting to `10m`) and terminate hung initialization steps cleanly with a descriptive error, so that stuck scripts do not block Workspace startup indefinitely.
13. As a Workspace user, I want `rc-kube setup apply` to idempotently install `UserSpace.Tools` via `mise` or `proto` (default `auto` -> `mise`) into `/home/agent`, so that user-space toolchains survive Pod replacement without requiring an OCI image rebuild.
14. As a Workspace user, I want `rc-kube setup apply` to clone my configured `Dotfiles` repository (respecting `ref`, `targetPath` defaulting to `~/dotfiles`, and optional `installCommand` or auto-detected `install.sh`/`bootstrap.sh`) using step-scoped credentials, so that my personal shell environment is ready on first boot.
15. As a Workspace user, I want `rc-kube setup apply` to materialize `InlineFile` entries strictly under `~/*` or `/workspace/*` with requested file permissions (default `0644`) and `overwrite: false` safety by default, so that non-sensitive config files are seeded without clobbering user edits on re-run.
16. As an agent or developer connecting via `WorkspaceExec`, `execd`, `envd`, or SSH, I want all entrypoints to inherit the same merged runtime environment (`00-merged.env` for `execve` and `10-hooks.sh` for interactive/login shells), including `Workspace.Spec.Env`, `PathPrepend`, and `ShellHook`, so that commands behave identically regardless of how I connect.
17. As a Python/ML developer running in a non-root (`uid=1000`, `drop ALL`) Workspace without `/etc/passwd` entries or writable system directories, I want baseline environment variables (`USER`, `LOGNAME`, writable `HOME`, `XDG_CACHE_HOME`, `PYTHONPYCACHEPREFIX`, `TRITON_CACHE_DIR`, `TORCHINDUCTOR_CACHE_DIR`, `PIXI_CACHE_DIR`) automatically present in the runtime environment and runner images, so that `torch.compile`, Triton JIT, `pip`, and `pixi` work out of the box without `getpwuid` or `EROFS` failures.
18. As a Kubernetes operator, I want `WorkspaceSpec` to remain a generic runtime primitive (without embedding `EnvSpec` directly), so that control planes and direct CRD users can compose `Workspace`s cleanly without tight coupling to any single authoring format.

## Implementation Decisions

- **Canonical `pkg/envspec` module (zero Kubernetes dependencies):**
  - Build `pkg/envspec` using only Go standard library, YAML/JSON parsing, and an RFC 8785 JCS canonicalizer. Keep it completely free of `k8s.io/*`, `controller-runtime`, and `internal/` imports.
  - Define `EnvSpec` (`schemaVersion: "envspec/v1"`), `PlatformSpec`, `BaseSpec`, `BakeSpec`, `BakeLayer`, `DevContainerFeature`, `OverlayRef`, `UserSpec`, `DotfilesSpec`, `InlineFile`, `EnvValue` (`literal` | `secret` + UI-only `Label`), `LifecycleStep`, `RuntimeSpec`, `CompileTarget`, and `ResolvedEnv`.
  - **V1 `Bake.Dockerfile` decision:** Omit `Bake.Dockerfile` from the V1 public schema and validation surface (deferring it to V2 when Tier-2 ephemeral `buildkitd` Pod isolation is introduced); leave a `TODO:` marker noting the V2 Tier-2 unlock condition.
  - Enforce strict validation rules: `InlineFile.Path` must resolve cleanly under `~/` or `/workspace/` with no path traversal (`..`); `DevContainerFeature.With` values are restricted to `string | bool | int64` (no floats, guaranteeing deterministic JCS serialization).
  - Compute `buildKey = SHA256("envspec.build.v1:" + JCS(platform, baseDigest, bake, overlays, builderVersion))` and `contentHash = SHA256("envspec.content.v1:" + JCS(buildKey, userSpace, runtime))` after stripping `EnvValue.Label`.
  - Implement two pure front-end compilers inside `pkg/envspec`: a `.devcontainer/devcontainer.json` (JSONC) compiler and a repository auto-detector inspecting `pixi.toml`, `mise.toml`, `package.json`, `go.mod`, and `pyproject.toml`.

- **`WorkspaceLifecycleAction` CRD & controller isolation:**
  - Extend `WorkspaceLifecycleAction` in the `workspaces/v1alpha1` API with optional `name`, `runPolicy` (`Always` default | `Once`), `timeout` (`*metav1.Duration`, default `10m`), `image`, `env` (`[]corev1.EnvVar` with CEL validation allowing literal values, `secretKeyRef`, and `configMapKeyRef`), `secretRefs`, `configMapRefs`, and `resources` (`corev1.ResourceRequirements`). Keep `WorkspaceSpec` free of `EnvSpec` fields.
  - Regenerate CRDs, RBAC, and DeepCopy artifacts via `make manifests generate`.
  - Enforce `runPolicy: Once` inside `rc-kube lifecycle` via a persistent content-addressed marker under `/home/agent/.rc/lifecycle-done/<step-hash>` (hashing normalized step name, command/script, and workingDirectory, excluding secret values): unchanged `Once` steps skip in ~0ms on subsequent `Suspend -> Wake` / Pod replacements, while edited `Once` steps re-run once under their new hash. `UserSpace.Setup` maps to `runPolicy: Once`; `UserSpace.Maintenance` maps to `runPolicy: Always`.
  - Update `Workspace` reconciliation and platform Pod compilation so each `rc-initialize-N` initContainer mounts only its own step-scoped `secretRefs`/`configMapRefs`, applies its own `env`/`image`/`resources`, and enforces its `timeout` inside `rc-kube lifecycle`. Verify step secret/configMap references during dependency resolution and include step definitions in the Workspace topology hash.
  - Ensure step-scoped secrets and env vars are strictly absent from sibling `rc-initialize-*` initContainers and from the main `rc-kube` `runtime` container.

- **`rc-kube setup apply` for writable `UserSpace`:**
  - Add the `setup apply` subcommand to `rc-kube` (accepting a JSON/YAML `UserSpec` payload via flag or file).
  - Execute idempotently inside `rc-initialize-N` or a live `execd` session: install tools via `mise` or `proto`, clone/update `Dotfiles` and run its install script (auto-detecting `install.sh`/`bootstrap.sh` when `installCommand` is omitted) using a marker so re-runs do not clobber user changes, and write `InlineFile` entries with path-jail validation, mode, and `overwrite` guard.

- **Unified runtime environment activation (`00-merged.env` / `10-hooks.sh`):**
  - Materialize a single merged runtime environment (`00-merged.env` for `execve` and `10-hooks.sh` for interactive/login shells) combining: (1) non-root baseline defaults (`USER`, `LOGNAME`, `HOME`, `XDG_CACHE_HOME`, `PYTHONPYCACHEPREFIX`, `TRITON_CACHE_DIR`, `TORCHINDUCTOR_CACHE_DIR`, `PIXI_CACHE_DIR`), (2) `Workspace.Spec.Env` (resolved via the same safe pattern used for resident services), and (3) `PathPrepend` / `ShellHook` (with an extension seam ready for Spec 2's `WorkspaceSetup` activation metadata).
  - Load `00-merged.env` in `rc-kube`'s process supervisor so `WorkspaceExec`, `execd`, `envd`, and SSH sessions all inherit the exact same environment, and source `10-hooks.sh` for interactive shells.
  - Update base runner images to ensure the baseline non-root environment variables and `ca-certificates` are present by default.

## Testing Decisions

- **Good test principles:** Test external behavior at the highest seam (public package APIs, envtest Kubernetes reconciliation, real `rc-kube` subprocess execution) without asserting internal helper call sequences. Run all Go tests with `-race`.
- **Modules and seams to test:**
  1. **`pkg/envspec` unit & golden tests:** Validate canonicalization, JCS determinism (proving `EnvValue.Label` changes never mutate `buildKey` or `contentHash`, while secret ref ID changes do), validation error cases (path traversal, float feature options, disallowed `Dockerfile`), JSON Schema generation, `.devcontainer.json` compilation fixtures, and repo auto-detection against temporary fixture directories.
  2. **Controller envtest suite (following existing Ginkgo + Gomega `suite_test.go` prior art):** Reconcile `Workspace` CRs with multi-step `spec.lifecycle.initialize` actions carrying distinct `secretRefs`, `configMapRefs`, `env[].valueFrom`, `image`, `timeout`, and `resources`; assert the rendered PodSpec isolates every step's secrets from sibling initContainers and from the `runtime` container, surfaces degraded conditions on missing secret refs, and updates the topology hash on step edits.
  3. **`rc-kube` integration tests (following existing `internal/rckube` and `internal/lifecycle` test prior art):** Execute `rc-kube setup apply` against a temp home directory to verify idempotent `InlineFile` writes, path-jail rejection, `overwrite: false` preservation, and dotfiles install marker behavior; execute `rc-kube lifecycle` to verify `runPolicy: Once` skips on re-run until the step definition changes while `runPolicy: Always` runs every time, and verify `timeout` deadline termination; verify `WorkspaceExec`, `execd`, `envd`, and SSH process launches all observe `00-merged.env` variables and non-root baseline vars.

## Out of Scope

- `pkg/envbuilder`, BuildKit LLB compilation, `WorkspaceSetup` CRD (`ImageVolume`), and `WorkspaceSetupJob` CRD (covered in **Spec 2**).
- `Bake.Dockerfile` and Tier-2 ephemeral `buildkitd` Pod isolation (deferred to V2).
- Nix `/nix/store` layered closures, `nix-ld` in runner images, and eStargz/SOCI lazy pulling (deferred to V3).
- Multi-container Compose, PVC storage classes, cloud GPU SKUs, billing, and external control-plane secret storage or UI integrations.

## Further Notes

- `rc-kube setup apply` intentionally keeps its command name while targeting writable `UserSpace` state on `/home/agent`; in documentation and CRD naming, `WorkspaceSetup` remains strictly reserved for immutable read-only capability bundles (ADR-0004).
- All `pkg/envspec` fixtures and tests must use reserved placeholder domains (`example.com`, `registry.example.com`) and generic paths (`/home/agent`, `/workspace`) with zero private cluster or host data.
