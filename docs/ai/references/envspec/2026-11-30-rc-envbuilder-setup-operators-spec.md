# Spec 2: rc Operators — `pkg/envbuilder`, `WorkspaceSetup` (`ImageVolume`), and `WorkspaceSetupJob`

> Status: Ready for Implementation (`ready-for-agent`)
> Migration notice (2026-12-02): the BuildKit builder described here was replaced by building in place in the device sandbox; see [In-sandbox setup capture](2026-12-02-in-sandbox-setup-capture-design.md) and [ADR-0014](../../../adr/0014-build-envspecs-with-workspace-setup-jobs.md). This note is kept as historical evidence.
> Path notice (2026-12-03): `pkg/envspec`, `pkg/envbuilder`, and `pkg/fslayer` moved to the `envbuild/` module (`envbuild/pkg/envspec`, `envbuild/pkg/builder` split into `builder`/`feature`/`registry`/`report`, `envbuild/pkg/fslayer`), and `rc-kube envbuild` became the `envbuild` binary.
> Rename notice (2026-12-03): envbuild was renamed enva on 2026-12-03 (module `enva/`, binary `enva`, image `images/enva`).
> Rename notice (2026-12-03): the EnvSpec `bake` section is now `system` (`BakeSpec` is `SystemSpec`, `BakeLayer` is `SystemLayer`), and `buildKey` hashes the `system` key.
> Target Repository: `rc`
> Dependencies: [Spec 1: rc Core — EnvSpec IR, Lifecycle Isolation & Unified Runtime Activation](2026-11-30-rc-envspec-runtime-spec.md)
> Related: [Terms and Concepts](../../../TERMS_AND_CONCEPTS.md), [ADR-0004](../../../adr/0004-compose-workspaces-from-environments-and-setups.md), [ADR-0011](../../../adr/0011-workspace-image-upgrades.md), [ADR-0014](../../../adr/0014-build-envspecs-with-workspace-setup-jobs.md), [ImageVolume & BuildKit Evidence](2026-11-30-imagevolume-and-buildkit-evidence.md)

## Problem Statement

Having a declarative `EnvSpec` IR (Spec 1) is not enough if users and control planes still have to build custom OCI images manually outside the cluster or bake every Python/CUDA/toolchain combination into monolithic Runner Images. Baking everything into one image causes combinatorial image explosion and slow cold pulls, while installing system packages at runtime fails in non-root (`uid=1000`, `drop ALL`) Workspaces.

At the same time, Kubernetes 1.36+ (`containerd >= 2.3`) supports native read-only OCI `ImageVolume` mounts (~1s warm startup, zero-copy sharing across Pods), and external control planes intentionally interact with `rc` strictly through Kubernetes CRDs without importing `rc` Go modules. `rc` therefore needs both cluster-native `EnvSpec` compilation (`WorkspaceSetupJob` + `pkg/envbuilder`) and composable read-only capability mounting (`WorkspaceSetup`).

## Solution

Deliver three tightly aligned components in `rc`:

1. **`pkg/envbuilder`**: A BuildKit LLB compiler library that compiles `EnvSpec` recipes into immutable OCI `image@sha256` artifacts (handling pre-build `HEAD bk-<buildKey>` 0s cache hits, Dev Container Feature pre-fetch with uncompressed-tar sniffing and `check_allowed` validation via `llb.Local` `rw` bind-mounts, `apt` `docker-clean` hygiene, persistent cache mounts, `--export-cache type=registry,mode=max`, and constant-prefix Pixi/Conda `WorkspaceSetup` images with pre-evaluated `activate.d` env diffs, `JUPYTER_PATH` kernels, and `0:0` `0644`/`0755` tar normalization).
2. **`WorkspaceSetup` CRD & Controller (ADR-0004)**: Manage versioned, immutable read-only capability bundles backed by Kubernetes `ImageVolume`s, attached via ordered `Workspace.Spec.Setups` references with OS/arch/libc compatibility checks, deterministic `PATH` ordering, fail-closed env conflict checking, and dual activation through Spec 1's `00-merged.env` / `10-hooks.sh` seam.
3. **`WorkspaceSetupJob` CRD & Controller (ADR-0014)**: Orchestrate in-cluster rootless BuildKit builds from `EnvSpec`s, adopting battle-tested operator patterns (pure decision core, bounded CRD schemas, deterministic `buildKey`-hashed names, opt-in Secret labels to prevent confused-deputy attacks, 4 KiB prioritized `/dev/termination-log` `BuildResult` summaries, NDJSON stdout progress streaming, cross-Pod `buildkitd` OOM attribution, `Unschedulable` slot release, and `TCPMSS` clamping + `minFreeSpace` hygiene on BuildKit manifests).

## User Stories

1. As a platform operator, I want `rc` to provide a `WorkspaceSetup` CRD (ADR-0004) representing a reusable, versioned read-only capability bundle backed by an OCI image digest, so that multiple Workspaces can share multi-GB toolchains (such as PyTorch+CUDA or Pixi environments) at ~1s warm startup without copying files into `/home/agent`.
2. As a Workspace user, I want to attach an ordered list of `WorkspaceSetup` references on `Workspace.Spec.Setups`, so that my Workspace composes one Runner Image with zero or more additive toolchains cleanly.
3. As a Workspace operator, I want `Workspace` reconciliation to validate OS, architecture, and libc compatibility between the Workspace and every referenced `WorkspaceSetup`, so that incompatible binaries fail closed before Pod creation.
4. As a Workspace user, I want deterministic `PATH` ordering (following `Workspace.Spec.Setups` precedence) and fail-closed conflict checking when two `WorkspaceSetup`s declare conflicting values for the same environment variable (unless explicitly resolved by precedence), so that overlapping toolchains never silently break each other.
5. As a Workspace user, I want `WorkspaceSetup` activation metadata (`PathPrepend`, `Env`, `JupyterPath`, `ShellHookPath`) to feed directly into `00-merged.env` and `10-hooks.sh`, so that mounted setups work identically across `WorkspaceExec`, `execd`, `envd`, SSH, and Jupyter kernels.
6. As a Jupyter user, I want Pixi/Conda `WorkspaceSetup`s containing `ipykernel` to emit `<mountPath>/share/jupyter/kernels/<name>/kernel.json` with full activated environment variables and append `<mountPath>/share/jupyter` to `JUPYTER_PATH` without shadowing `/usr/local/share/jupyter/kernels`, so that multiple kernels coexist seamlessly.
7. As a Workspace operator, I want adding, removing, or upgrading a `WorkspaceSetup` on an existing Workspace to be treated as a topology change that replaces the runtime Pod only when no executions are active (preserving `/home/agent` and Worktrees), so that running processes are never disrupted unexpectedly.
8. As a Kubernetes control plane or `rcctl` user, I want to create an immutable `WorkspaceSetupJob` CR containing an `EnvSpec`, target registry destination, and optional secret references, so that `rc` compiles the recipe in-cluster into a `ResolvedEnv` (`image@sha256` and/or `WorkspaceSetup` revisions) without requiring callers to import `rc` Go packages.
9. As a build user, I want `pkg/envbuilder` to run a pre-build registry `HEAD` check on `bk-<buildKey>` before invoking BuildKit, so that identical recipes return a cache hit in ~0s.
10. As a Dev Container user, I want `pkg/envbuilder` to pre-fetch Dev Container Feature OCI blobs (sniffing uncompressed POSIX tar despite `.tgz` titles), validate them via `needy`-style `check_allowed` (blocking `privileged`, `capAdd`, `securityOpt`, `mounts`, and `entrypoint`), and mount them via `llb.Local` `rw` bind-mounts, so that Features install cleanly under rootless BuildKit with zero staging leftovers in final image layers.
11. As a Debian/Ubuntu image builder, I want `pkg/envbuilder` to remove `/etc/apt/apt.conf.d/docker-clean` and set `APT::Keep-Downloaded-Packages "true"` before `apt` package and Feature steps while attaching persistent cache mounts, so that `apt` caching actually works across builds.
12. As a Pixi/Conda user, I want `pkg/envbuilder` to build Pixi/Conda `WorkspaceSetup` artifacts directly at their canonical mount path (`/opt/rc/setups/<name>`), remove dangling symlinks, pre-evaluate `pixi shell-hook --as-is -s bash` (executing `etc/conda/activate.d/*.sh`), embed the resulting env diff in `io.ayaka.rc.setup.v1`, and normalize tar ownership/permissions to `0:0` `0644`/`0755`, so that shebangs and non-root read-only `ImageVolume` mounts work reliably.
13. As a security engineer, I want `WorkspaceSetupJob` build-time secrets (`Bake.Env` / `BakeLayer.Env` of type `secret`) to be passed solely via BuildKit `llb.AddSecret` (`/run/secrets/<key>` in `tmpfs`) with env-prefix protection — and strictly excluded from `--build-arg`, image `ENV`, `buildKey`, `contentHash`, and cache keys (never hashing secret values into cache-busting inputs) — so that secrets cannot leak via offline hash-oracle attacks or pollute `buildKey` deduplication across tenants, while explicit rebuilds (`--no-cache` / new job) remain available when a user wants to force a fresh build after rotating credentials.
14. As a cluster security administrator, I want any user-namespace Secret referenced by a `WorkspaceSetupJob` (registry credentials, build secrets, or repository tokens) to require an explicit opt-in label (`rc.ayaka.io/build-secret: "true"`), so that namespace tenants cannot trick the controller into reading arbitrary Secrets.
15. As a user or AI agent diagnosing a failed build, I want `WorkspaceSetupJob` to emit normalized NDJSON progress events to Job stdout and write a bounded (<= 4 KiB, priority-trimmed) structured `BuildResult` JSON to `/dev/termination-log`, so that `WorkspaceSetupJob.Status` immediately surfaces `phase`, `resolvedEnv`, `steps` (up to 20), `omittedSteps`, `failedStep`, `cacheStats`, and `phaseDurations` without overloading etcd.
16. As an operator troubleshooting build failures, I want the `WorkspaceSetupJob` controller to inspect both the Job Pod and the Tier-1 `buildkitd` Pod for `OOMKilled` status, so that daemon memory exhaustion is reported explicitly as `OutOfMemory` rather than an opaque `BuildFailed`.
17. As a cluster administrator, I want `WorkspaceSetupJob` admission to enforce per-namespace and cluster-wide concurrency limits, deduplicate concurrent creates via deterministic `buildKey`-hashed names, and handle `Unschedulable` build daemons with slot release after a grace period, so that one stalled build cannot head-of-line block the cluster.
18. As a cluster administrator deploying BuildKit, I want reference rootless `moby/buildkit:rootless` StatefulSet manifests under `config/` configured with `appArmorProfile: Unconfined`, `seccompProfile: Unconfined`, `SETUID`/`SETGID`, `runAsUser: 1000`, `--oci-worker-no-process-sandbox`, `minFreeSpace = "20%"`, `networkMode = "bridge"` + `TCPMSS --clamp-mss-to-pmtu`, and a strict `NetworkPolicy` blocking `169.254.169.254` and private/cluster CIDRs, so that builds are secure and do not hang on overlay MTU networks or trigger node disk eviction.

## Implementation Decisions

- **`pkg/envbuilder` library (Go `moby/buildkit/client/llb`):**
  - Add `github.com/moby/buildkit` client/LLB and OCI registry/tar dependencies.
  - Implement a typed LLB compiler supporting two output modes from `CompileTarget`:
    - `Flatten: false` (default on Linux K8s 1.36+): compiles `Bake` (`packages`, `layers` with `Feature` or `Run`) into `envs/<repo>:bk-<buildKey>` (`@sha256:...`) and each relocatable `Overlay` (`pixi`, `proto`, `oci`, `weights`) into `setups/<name>:bk-<overlayKey>` (`@sha256:...`) with `io.ayaka.rc.setup.v1` activation labels and `0:0` `0644`/`0755` tar normalization.
    - `Flatten: true` (for non-Linux or external single-image targets): folds overlays into the baked image via `COPY --from`.
  - Pre-fetch Dev Container Feature tarballs in Go, sniff uncompressed tar vs gzip, validate metadata with `check_allowed` (rejecting `privileged`, `capAdd`, `securityOpt`, `mounts`, `entrypoint`), unpack to digest-keyed directories, and mount via `llb.Local` `rw` bind-mounts.
  - Export images with `compression=zstd` and `--export-cache type=registry,mode=max` / `--import-cache` alongside persistent cache mounts (`apt`, `rattler`/`pixi`, `uv`).
  - Short-circuit builds via registry `HEAD` on `bk-<buildKey>` before constructing or solving LLB.
  - Reject `Bake.Dockerfile` if encountered (V2 Tier-2 scope).

- **`WorkspaceSetup` CRD & `Workspace` `ImageVolume` composition:**
  - Scaffold `WorkspaceSetup` in `workspaces/v1alpha1` using `kubebuilder create api`.
  - Define immutable revision metadata: `image` (`@sha256:...`), `platform` (`os`, `arch`, `libc`, `cudaDriverMin`), `mountPath` (default `/opt/rc/setups/<name>`), optional `subPath` (enforcing real directories only, never absolute symlinks), and `activation` (`pathPrepend`, `env`, `jupyterPath`, `shellHookPath`).
  - Add `Setups []WorkspaceSetupRef` on `WorkspaceSpec` and `ResolvedSetups []ResolvedWorkspaceSetup` on `WorkspaceStatus`.
  - In `Workspace` reconciliation and Pod compilation: resolve and pin ordered `WorkspaceSetup` revisions, verify platform compatibility, perform fail-closed env conflict checking, include resolved setup digests in the Workspace topology hash, emit `corev1.Volume{Image: &corev1.ImageVolumeSource{...}}` + `readOnly: true` `VolumeMount`s (with `subPath`), and merge setup activations into Spec 1's `00-merged.env` and `10-hooks.sh` generator.
  - Enforce active-execution safeguards before replacing a running Pod when `Workspace.Spec.Setups` changes (matching existing worktree/image upgrade semantics).

- **`WorkspaceSetupJob` CRD & Controller:**
  - Scaffold `WorkspaceSetupJob` in `workspaces/v1alpha1` using `kubebuilder create api`.
  - Enforce CEL immutability (`self == oldSelf`) on `WorkspaceSetupJob.Spec` and explicit `maxLength`/`maxItems`/`maxProperties` bounds on all strings, arrays, and maps (verified by an automated schema-bounding unit test).
  - Structure controller logic with a pure, IO-free decision package (name derivation from `buildKey`, deduplication, concurrency admission, cross-Pod OOM attribution, `BuildResult` 4 KiB priority truncation, and `batch/v1 Job` rendering) separate from the Kubernetes reconciler.
  - Validate that every Secret referenced by `WorkspaceSetupJob` carries the opt-in label `rc.ayaka.io/build-secret: "true"` before creating the build Job.
  - Execute builds via a hardened non-root `batch/v1 Job` (`backoffLimit: 0`, `runAsUser: 1000`, `readOnlyRootFilesystem: true`, `drop: ["ALL"]`, `automountServiceAccountToken: false`, `activeDeadlineSeconds` defaulting to `1h`) running an `rc-builder` / `rc-kube` entrypoint that invokes `pkg/envbuilder` against the Tier-1 rootless `buildkitd` daemon, streams normalized NDJSON progress to stdout, and writes the bounded `BuildResult` JSON to `/dev/termination-log`.
  - On completion, decode `/dev/termination-log` into `WorkspaceSetupJob.Status` (`Phase`: `Pending -> Building -> Succeeded | Failed | Cancelled`, `ResolvedEnv`, `Steps`, `OmittedSteps`, `FailedStep`, `CacheStats`, `PhaseDurations`, `Conditions`), optionally create/update referenced `WorkspaceSetup` CR revisions, and retain the Job Pod briefly (`ttlSecondsAfterFinished`) while exposing a log-streaming seam for upstream control planes and `rcctl`.
  - Ship Tier-1 rootless `moby/buildkit:rootless` StatefulSet, `buildkitd.toml` (`minFreeSpace = "20%"`, `networkMode = "bridge"`), `TCPMSS --clamp-mss-to-pmtu` startup rule, strict `NetworkPolicy`, and `ValidatingAdmissionPolicy` reference manifests under `config/`.

## Testing Decisions

- **Good test principles:** Test observable behavior through pure decision functions, envtest Kubernetes reconciliation, and real rootless BuildKit integration tests; avoid asserting private LLB graph internals where observable output layers and manifest metadata can be checked instead.
- **Modules and seams to test:**
  1. **Pure decision & schema core unit tests (cluster-free, `-race`):** Test `buildKey` job-name determinism, concurrency admission & slot release, cross-Pod OOM attribution, 4 KiB `/dev/termination-log` truncation priority order, Job/StatefulSet manifest rendering, and an automated schema-bounding test asserting every CRD string/array/map has explicit bounds.
  2. **Envtest controller suites (Ginkgo + Gomega, following existing `internal/controller/workspaces` prior art):**
     - `WorkspaceSetup` + `Workspace`: assert ordered `ImageVolume` volume/mount rendering (including `subPath`), OS/arch/libc rejection, fail-closed env conflict rejection, active-execution deferral on Setup upgrade, and merged `00-merged.env`/`10-hooks.sh` output.
     - `WorkspaceSetupJob`: assert `Pending -> Building -> Succeeded/Failed/Cancelled` transitions, opt-in Secret label enforcement, `/dev/termination-log` status decoding, cross-Pod `OOMKilled` attribution, and automatic `WorkspaceSetup` revision publication.
  3. **Real BuildKit + Kind integration tests (opt-in / e2e):** Run `pkg/envbuilder` against a real rootless `buildkitd` for (a) an `apt` + Dev Container Feature build asserting `LEFTOVERS_FOUND=0` and ~0s second-run `HEAD bk-<buildKey>` hit, and (b) a constant-prefix Pixi `WorkspaceSetup` build asserting `io.ayaka.rc.setup.v1` labels, `0:0` permissions, and `JUPYTER_PATH` kernel generation.

## Out of Scope

- Untrusted `Bake.Dockerfile` and Tier-2 per-build ephemeral `buildkitd` Pods (deferred to V2).
- `nix2container`-style layered Nix `/nix/store` `ImageVolume` builds, `nix-ld` in runner images, and eStargz/SOCI lazy pulling (deferred to V3).
- Multi-tenant billing, external KMS secret storage, cloud registry provisioning, cross-cluster registry GC, web UIs, and external agent/CLI integrations.

## Further Notes

- Lessons adopted from `zeabur-oss/builder`: pure IO-free decision core, CRD schema-bounding test, 4 KiB `/dev/termination-log` `BuildResult` + NDJSON stdout, cross-Pod `buildkitd` OOM attribution, opt-in Secret labels + `ValidatingAdmissionPolicy`, `TCPMSS` clamping, and `minFreeSpace = "20%"`.
- Lessons intentionally NOT adopted from `zeabur-oss/builder`: we keep Go `moby/buildkit/client/llb` + rootless `buildkitd` (instead of `buildctl` CLI + `privileged: true` in `hostUsers: false`), we do **not** hash secret values into cache-busting `secrets-hash` build-args (avoiding offline hash-oracle leaks and `buildKey` pollution), we combine local cache mounts with registry `--export-cache` + `HEAD bk-<buildKey>`, and we preserve reference-retained registry GC across suspended Workspaces (ADR-0011).
