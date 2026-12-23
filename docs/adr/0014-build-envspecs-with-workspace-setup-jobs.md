---
status: superseded
---

# ADR 0014: Build declarative EnvSpecs with WorkspaceSetupJob and WorkspaceSetup

> [!NOTE]
> **Superseded (2026-12-24).** `WorkspaceSetup` and `WorkspaceSetupJob` were not
> built. Environment Builds of a Workspace Environment replace them, and Prefix
> Environments replace read-only Setups. See
> [Terms and Concepts](../TERMS_AND_CONCEPTS.md).

[ADR-0004](0004-compose-workspaces-from-environments-and-setups.md) established
that a Workspace composes one Runner Image and zero or more read-only
`WorkspaceSetup` capability bundles. To make custom environments reproducible
without turning `Workspace` into a build orchestrator, rc needs a declarative
environment recipe (`EnvSpec`) and a cluster-native way to compile it into
immutable OCI artifacts.

## Decision

1. **Canonical single-container `EnvSpec` (`envbuild/pkg/envspec`)**: `EnvSpec`
   describes strictly a single-container filesystem and process-environment
   recipe (platform, base, system `bake`, read-only `overlays`, writable
   `userSpace`, and `runtime`). Multi-container topology, billing, quotas, and
   scheduling stay outside `EnvSpec`.
2. **In-cluster `WorkspaceSetupJob` CRD alongside `WorkspaceSetup` CRD**:
   rc owns both `WorkspaceSetup` (read-only OCI `ImageVolume` overlays per
   ADR-0004) and `WorkspaceSetupJob` (the controller-managed build resource
   that deduplicates builds by `buildKey`, publishes immutable
   `image@sha256` artifacts, and exposes build status and logs).
3. **Build in place, in the device sandbox**: a `WorkspaceSetupJob` Pod runs
   the setup steps as root inside the base image itself, under the same
   sandboxing `RuntimeClass` as devices (gVisor in production), and
   `envbuild` captures what the steps changed as one OCI layer on top of the
   base image (`envbuild/pkg/fslayer`). The builder is its own Go module
   (`envbuild/`) with its own binary and image, so it can become a separate
   project. The Pod splits into `prepare`, `run`, and
   `publish` stages so the setup steps never share a container with registry
   credentials. The controller refuses root setups without a sandboxing
   `RuntimeClass` unless a development flag allows the default runtime. See
   [the design note](../ai/references/envspec/2026-12-02-in-sandbox-setup-capture-design.md).
4. **`Workspace` stays generic**: `WorkspaceSpec` does not embed `EnvSpec`.
   Callers translate a `ResolvedEnv` into `Workspace.Spec.Image`,
   `Workspace.Spec.Setups`, extended `WorkspaceLifecycleAction` init steps
   (with per-step `env`, `secretRefs`, `configMapRefs`, `image`, `timeout`, and
   `resources`, calling `rc-kube setup apply` for writable `userSpace` state),
   and `Workspace.Spec.Env`.
5. **Unified runtime environment activation**: `Workspace.Spec.Env`,
   `WorkspaceSetup` activation metadata, and non-root baseline cache/user
   variables are materialized into `00-merged.env` and `10-hooks.sh` so
   `WorkspaceExec`, Data Plane (`execd`/`envd`), and SSH sessions share one
   consistent process environment.
6. **No `Bake.Dockerfile`**: the in-place builder runs shell steps, not a
   Dockerfile frontend, so V1 omits `Bake.Dockerfile` from the public schema.

## Considered Options

- **A shared rootless BuildKit daemon**: built and ran end to end first, then
  dropped. Sharing one daemon across tenants needed
  `--oci-worker-no-process-sandbox` (no cancellation, RUN steps see other
  builds' processes), left an unauthenticated daemon port, and needed cache
  scoping per tenant; it was also a second runtime to operate next to the
  device runtime.
- **Capture the gVisor rootfs upper layer on the node** (`runsc tar
  rootfs-upper`): exact and fast, but needs a privileged node agent with
  access to runsc state and only works under gVisor.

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
