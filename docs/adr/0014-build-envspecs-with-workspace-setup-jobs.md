---
status: proposed
---

# ADR 0014: Build declarative EnvSpecs with WorkspaceSetupJob and WorkspaceSetup

[ADR-0004](0004-compose-workspaces-from-environments-and-setups.md) established
that a Workspace composes one Runner Image and zero or more read-only
`WorkspaceSetup` capability bundles. To make custom environments reproducible
without turning `Workspace` into a build orchestrator, rc needs a declarative
environment recipe (`EnvSpec`) and a cluster-native way to compile it into
immutable OCI artifacts.

## Decision

1. **Canonical single-container `EnvSpec` (`pkg/envspec`)**: `EnvSpec`
   describes strictly a single-container filesystem and process-environment
   recipe (platform, base, system `bake`, read-only `overlays`, writable
   `userSpace`, and `runtime`). Multi-container topology, billing, quotas, and
   scheduling stay outside `EnvSpec`.
2. **In-cluster `WorkspaceSetupJob` CRD alongside `WorkspaceSetup` CRD**:
   rc owns both `WorkspaceSetup` (read-only OCI `ImageVolume` overlays per
   ADR-0004) and `WorkspaceSetupJob` (the controller-managed build resource
   that invokes rootless BuildKit via `pkg/envbuilder`, deduplicates builds by
   `buildKey`, publishes immutable `image@sha256` and `WorkspaceSetup`
   revisions, and exposes build status and logs).
3. **`Workspace` stays generic**: `WorkspaceSpec` does not embed `EnvSpec`.
   Callers translate a `ResolvedEnv` into `Workspace.Spec.Image`,
   `Workspace.Spec.Setups`, extended `WorkspaceLifecycleAction` init steps
   (with per-step `env`, `secretRefs`, `configMapRefs`, `image`, `timeout`, and
   `resources`, calling `rc-kube setup apply` for writable `userSpace` state),
   and `Workspace.Spec.Env`.
4. **Unified runtime environment activation**: `Workspace.Spec.Env`,
   `WorkspaceSetup` activation metadata, and non-root baseline cache/user
   variables are materialized into `00-merged.env` and `10-hooks.sh` so
   `WorkspaceExec`, Data Plane (`execd`/`envd`), and SSH sessions share one
   consistent process environment.
5. **Defer untrusted `Bake.Dockerfile` to V2**: V1 omits `Bake.Dockerfile` from
   the public schema until Tier-2 ephemeral per-build rootless `buildkitd` Pod
   isolation is in place.

## Considered Options

- **Library-only `pkg/envbuilder` invoked outside rc**: Rejected as the sole
  cluster path because external control planes intentionally manage rc through
  the Kubernetes API without importing rc's Go modules, and standalone rc users
  would lose cluster-native environment builds.
- **Embed `EnvSpec` directly inside `WorkspaceSpec`**: Rejected because it
  couples build lifecycle, registry credentials, and build failure retries to
  the persistent runtime `Workspace` resource.
- **Delay `WorkspaceSetup` / `ImageVolume` to a later phase**: Rejected because
  target Kubernetes clusters (1.36+) already support native `ImageVolume`, and
  landing `WorkspaceSetup` together with `WorkspaceSetupJob` avoids temporary
  flatten-only workarounds.

## Consequences

- External control planes can drive environment builds and read-only overlays
  strictly through Kubernetes CRDs (`WorkspaceSetupJob`, `WorkspaceSetup`,
  `Workspace`) while preserving their Go-module boundary.
- `WorkspaceLifecycleAction` init steps gain step-scoped secret isolation so
  bootstrap credentials never enter the main `runtime` container.
- Build logs and status become first-class observable state consumable by UIs,
  CLIs, and agent diagnostic tools.
