# EnvSpec References

Declarative `EnvSpec` manifest schema, front-end compilers (`.devcontainer/devcontainer.json`, repo auto-detection), the in-place setup builder, and `WorkspaceSetup` activation.

| Date | Document | Type | Summary |
| --- | --- | --- | --- |
| 2026-11-30 | [EnvSpec architecture design](2026-11-30-envspec-architecture-design.md) | `design` | Canonical `EnvSpec v1` IR, Bake vs. `ImageVolume` split, DevContainer/Pixi/Nix builders, and phased rollout |
| 2026-11-30 | [EnvSpec schema and multi-consumer API spec](2026-11-30-envspec-api-spec.md) | `spec` | Canonical `EnvSpec`/`ResolvedEnv` schema, multi-consumer field matrix, BuildKit/Nix mechanics, and registry GC |
| 2026-11-30 | [ImageVolume, Nix, and BuildKit DevContainer evidence](2026-11-30-imagevolume-and-buildkit-evidence.md) | `evidence` | Reproducible Kubernetes `ImageVolume` (Pixi/CUDA/Nix) and rootless BuildKit DevContainer Feature experiments |
| 2026-11-30 | [Spec 1: rc Core — EnvSpec IR, Lifecycle Isolation & Unified Runtime Activation](2026-11-30-rc-envspec-runtime-spec.md) | `spec` | Executable spec for `pkg/envspec`, `WorkspaceLifecycleAction` (`runPolicy` + secret isolation), `rc-kube setup apply`, and unified `00-merged.env`/`10-hooks.sh` activation |
| 2026-11-30 | [Spec 2: rc Operators — `pkg/envbuilder`, `WorkspaceSetup`, and `WorkspaceSetupJob`](2026-11-30-rc-envbuilder-setup-operators-spec.md) | `spec` | Executable spec for rootless BuildKit LLB compiler, ADR-0004 `WorkspaceSetup` (`ImageVolume`), and ADR-0014 `WorkspaceSetupJob` controller |
| 2026-12-02 | [In-sandbox setup capture for `WorkspaceSetupJob`](2026-12-02-in-sandbox-setup-capture-design.md) | `design` | Setup steps run as root in the base image under the device `RuntimeClass`; `rc-kube` captures the change as one OCI layer; replaces the shared BuildKit builder |
| 2026-12-04 | [Environments: the script is the Environment](2026-12-04-environments-multi-env-design.md) | `design` | EnvSpec is the source of truth; Draft editing records commands into it; PVC clone, OCI image, and replay are materialization paths; several environments per Workspace with per-shell switching |
| 2026-12-04 | [fslayer capture on macOS and Windows](2026-12-04-fslayer-macos-windows-evidence.md) | `evidence` | fslayer compiles and diffs accurately on macOS/Windows when scoped to package-manager prefixes; gaps: denied dirs abort Take, Windows junctions break WriteLayer, whole-home walks too slow |
| 2026-12-05 | [Shared environment cache](2026-12-05-shared-environment-cache-design.md) | `design` | Approved: toolchains, project environments, and caches keyed by content and published as immutable OCI images mounted with ImageVolume; no shared RWX store; a registry per namespace or tenant; directory-based activation |
| 2026-12-05 | [Environment store storage evidence](2026-12-05-environment-store-storage-evidence.md) | `evidence` | NFS RWX vs ZFS clone vs EBS snapshot clone vs ImageVolume vs cold install for pnpm, pixi, and mise: NFS writes take 18–45 min, clones cost a fixed 38–55 s, ImageVolume is ready in about 2 s once cached on the node |
