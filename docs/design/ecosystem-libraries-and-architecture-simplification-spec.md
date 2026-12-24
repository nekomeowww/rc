# Ecosystem Library Adoption & Architecture Simplification Spec (Phase 2)

> **Migration notice (2026-12-25):** the `internal/` package paths below predate the
> process-zone restructure. `internal/runtime/platform` is now `internal/k8s/podspec`,
> `internal/runtime/rckube` is `internal/rckube/supervisor` (with `shell`, `editsession`,
> and `install` split out), `internal/execution` is `internal/common/process` and
> `internal/k8s/podexec`, `internal/lifecycle` is `internal/common/lifecycle` and
> `internal/rckube/actions`, `internal/storagearchive` is `internal/objects/workspaces/archive`,
> `internal/repositoryaccess` and `internal/worktrees` are under `internal/objects/repositories/`,
> and the Pod-side protocol servers are `internal/datad/{envdserver,execdserver,sshserver,deviceserver}`.
> See the AGENTS.md project structure for the current layout.

## Problem Statement

As `rc` has grown across its three root binaries (`rc-manager`, `rc-kube`, and `rcctl`) and its standalone environment-builder module (`enva`), maintainers face increasing cognitive load and maintenance friction when navigating, extending, or hardening the codebase:

1. **Flat, fragmented package structure**: Navigating a single binary requires jumping across multiple horizontal directories, including a cross-cutting CLI layer and numerous single-file or micro-file internal packages, making it unclear which code belongs to a Custom Resource reconciler versus shared Kubernetes plumbing versus a specific binary.
2. **Repeated control-plane and CLI boilerplate**: Reconcilers across `Repository`, `RepositorySync`, `RepositoryExec`, `Worktree`, `WorktreeExec`, `Workspace`, `WorkspaceEnvironment`, `WorkspaceExec`, and `Actor` repeat the same optimistic-lock status retry loops, finalizer guards, condition updates, active-Pod PVC scans, PVC resize observations, and one-shot `Job` state machines. `rcctl` commands similarly repeat cluster connection, namespace resolution, condition polling, size parsing, confirmation prompts, and age/byte formatting.
3. **Hand-rolled infrastructure where mature libraries or modern stdlib exist**: The Data Plane Gateway uses bounded maps that clear all entries at capacity (risking auth thundering herds and rate-limit resets), lacks circuit breaking around external gRPC authentication, duplicates bandwidth shaping across HTTP and SSH, and omits RPC-level OpenTelemetry instrumentation on `envd` ConnectRPC endpoints. Meanwhile, `rc-kube` lacks panic recovery around in-Pod SSH/SFTP session goroutines, and the repository still carries a heavy `k8s.io/kubectl` dependency for a single QoS helper.
4. **Inconsistent Go idioms and testing harnesses**: Code mixes multiple pointer-boxing, defaulting, map-sorting, and collection-iteration styles instead of standardizing on Go 1.26/1.27 stdlib and `samber/lo`; time-dependent components each invent their own clock function; and tests lack goroutine-leak detection and shared fake-client/scheme fixtures.

## Solution

Simplify `rc` in cohesive, non-breaking slices by combining **selective adoption of battle-tested Go and Cloud-Native libraries**, **modern Go 1.26/1.27 and `controller-runtime` idioms**, **four lightweight internal/`pkg/` abstractions**, and **Kubernetes-style vertical component organization**:

- Replace fragile hand-rolled caching, resilience, telemetry, and validation primitives with proven libraries (`maypok86/otter/v2`, `go.uber.org/goleak`, `connectrpc.com/otelconnect`, `failsafe-go/failsafe-go`, `google/go-cmp`, `k8s.io/utils/clock`, `controller-runtime` Typed Server-Side Apply, `remotecommand.NewFallbackExecutor`, `apimachinery/pkg/util/validation`, and `shellescape`), while removing the unnecessary `k8s.io/kubectl` dependency.
- Consolidate repeated Kubernetes controller plumbing into `pkg/k8s` (`reconcilex`, expanded `conditions`, expanded `volumeclaim`, and `podresize`) and unify the three one-shot `Job` reconcilers into a single generic `OneShotJobReconciler`.
- Organize `internal/datad` symmetrically into `middlewares` and `protocols` (`ssh`, `execd`, `envd`) on both `gateway` and `sandbox`, backed by a shared `pkg/ratelimit` library and a unified `sandbox` host with panic recovery and ConnectRPC auth/telemetry interceptors.
- Reorganize `internal/` vertically by binary/component (eliminating the horizontal `internal/cli` layer and collapsing micro-packages), unify `rcctl` command/polling/prompt plumbing, and adopt Go 1.27 concrete-type generic methods once the toolchain target is bumped.

## User Stories

1. As a maintainer, I want `rc-manager`, `rc-kube`, and `rcctl` to be organized vertically by component so that I can open one top-level directory per binary and immediately understand where to start reading.
2. As a maintainer, I want `internal/controllers` to separate Custom Resource reconciliation logic from generic Kubernetes plumbing so that reconcilers read as concise domain state machines.
3. As a maintainer, I want a reusable optimistic-lock status patcher and finalizer guard in `pkg/k8s` so that I never have to hand-write retry-on-conflict status loops or finalizer add/remove boilerplate again.
4. As a maintainer, I want `pkg/k8s/conditions` to cover setting, clearing, and inspecting Pod, Job, PVC, and CRD conditions so that condition logic is consistent across all reconcilers.
5. As a maintainer, I want a single `ActivePodsUsingClaim` helper and unified StorageClass and PVC-resize helpers in `pkg/k8s/volumeclaim` so that PVC ownership and expansion logic is not duplicated between `repositories` and `workspaces`.
6. As a maintainer, I want Pod in-place resize helpers promoted into `pkg/k8s/podresize` without importing `k8s.io/kubectl` so that the module dependency graph stays lean.
7. As a maintainer, I want `RepositoryExec`, `WorktreeExec`, and `RepositorySync` to share a single generic one-shot `Job` reconciler engine so that `JobLost`, `JobConflict`, finalizer, and hold-release semantics cannot drift between them.
8. As a maintainer, I want controllers to use `controller-runtime` native Typed Server-Side Apply instead of manual `CreateOrUpdate` and RBAC reconciliation helpers so that desired resource states are applied declaratively without read-before-write conflicts.
9. As a maintainer, I want `rc-manager` to register its reconcilers through a declarative registration table rather than copy-pasted imperative blocks so that adding a new controller is a one-entry change.
10. As a platform operator, I want the Data Plane Gateway auth cache and IP rate limiter to use bounded TTL/LRU eviction via `otter/v2` so that hitting the entry cap never flushes the entire map or causes an authentication thundering herd.
11. As a platform operator, I want Data Plane Gateway gRPC authentication calls and `rc-kube` service restarts to use `failsafe-go` circuit breaking and jittered backoff so that a stalled auth backend cannot exhaust gateway goroutines.
12. As a platform operator, I want HTTP and SSH bandwidth shaping and client-IP extraction to share one `pkg/ratelimit` implementation so that traffic policies behave identically across protocols.
13. As a platform operator, I want `envd` ConnectRPC endpoints to emit standard RPC OpenTelemetry spans and metrics via `otelconnect` and enforce user validation in a shared ConnectRPC auth interceptor so that observability and auth are uniform across every RPC.
14. As a platform operator, I want in-Pod SSH and SFTP session goroutines in `rc-kube` to run behind panic-recovering middleware so that a bug in one client stream never crashes PID 1 or terminates other sessions in the `Workspace`.
15. As a maintainer, I want `internal/datad/gateway` and `internal/datad/sandbox` to mirror each other with symmetric `middlewares` and `protocols` (`ssh`, `execd`, `envd`) packages so that tracing or adding a protocol end-to-end is straightforward.
16. As a maintainer, I want `internal/datad/sandbox` to expose a unified `Host` and `RuntimeEnv` handling SPIFFE mTLS, graceful shutdown, OTel middleware, activity touching, path resolution, and default shell selection so that `envd`, `execd`, and `ssh` stop duplicating server bootstrap code.
17. As a maintainer, I want `rckube` supervisor process fan-out to use a single generic non-blocking `Broadcaster` in `pkg/syncx`, and SSH config fragment and credential-alias helpers to be separated from the core process table so that the supervisor is easy to reason about.
18. As a maintainer, I want `rckube` Windows `GIT_SSH_COMMAND` quoting to use the existing `shellescape` dependency instead of hand-rolled string replacement.
19. As a user of `rcctl`, I want `rcctl` and `rc-kube` to remain free of reflection-based dependency injection containers so that CLI commands start instantaneously and the in-Pod daemon stays minimal.
20. As a user of `rcctl`, I want Pod exec streaming to use `remotecommand.NewFallbackExecutor` (WebSocket with SPDY fallback) so that interactive sessions work reliably across modern Kubernetes proxies and clusters.
21. As a maintainer of `rcctl`, I want shared `WithCluster`, `WaitUntil`, `NewDeleteCommand`, `Prompt`, and `ParsePositiveSize` helpers plus `pkg/output` age and nil-pointer formatters so that commands do not duplicate cluster setup, polling loops, or TTY prompts.
22. As a maintainer of `rcctl`, I want `RepositoryExec` and `WorktreeExec` CLI clients and commands to share a generic one-shot exec runner and want `commands/repositories` flattened so that repository and worktree commands follow one consistent style.
23. As a maintainer, I want consistent Go 1.26/1.27 idioms (`new(expr)`, `cmp.Or`, `slices.Sorted(maps.Keys(...))`, `maps.Clone`, `samber/lo` for functional transforms) and standard Kubernetes DNS-1123 validation across the repository so that there are no competing helper styles.
24. As a maintainer, I want Go 1.27 concrete-type generic methods on `pkg/echox`, `rcctl` command context, `pkg/k8s/reconcilex`, `pkg/output`, and test helpers (once the module and CI toolchain target Go 1.27) so that generic operations read as fluent method calls.
25. As a maintainer, I want all time-dependent components to accept `k8s.io/utils/clock.PassiveClock`, tests to use `k8s.io/utils/clock/testing`, `testing/synctest`, `google/go-cmp`, `go.uber.org/goleak`, `pgregory.net/rapid`, and a shared `k8stest` fake-client fixture so that tests are deterministic, leak-free, and concise.
26. As a maintainer, I want top-level reconcilers to express only high-level control flow (`Observe → Plan → Act → Publish`) while CR validation, capability checks, topology hashing, and Pod/Job/PVC spec synthesis live in pure, client-free planner modules so that control flow is readable at a glance.
27. As a maintainer, I want platform OS differences, credential projection, environment materialization, data-plane protocols, and execution targets to be encapsulated behind pluggable Provider interfaces so that new backends or protocols can be added without scattering `switch`/`if` branches across controllers and gateways.
28. As a maintainer, I want exec responsibilities split cleanly into an initialization layer (runtime, PTY, and credential setup) and a streaming transport layer (pipe/exec/fan-out) so that transport changes do not entangle process setup.
29. As a platform operator, I want `rc-manager` and `rc-kube` Pods to automatically size `GOMEMLIMIT` from container cgroups (`automemlimit`), use context-native WebSockets (`coder/websocket`), and enforce CRD cross-field invariants via Kubernetes CEL (`XValidation`) so that runtime stability and admission validation improve without extra webhook infrastructure.
30. As a maintainer, I want automated architecture and call-graph metrics (`goda`, `callgraph`, `go-callvis`, `gocognit`, and layer-boundary linting) so that complexity hotspots and cross-layer drift are caught objectively rather than by manual inspection.

## Implementation Decisions

### 1. Five-Layer Architecture & Provider Seams

Separate **control flow / orchestration** from **pure data, validation, and spec compilation** across five explicit layers (dependencies flow strictly downward):

- **Layer 0 — Domain Model & Primitives**: CRD schemas (`apis`), pure Kubernetes primitives (`pkg/k8s`), wire protocol types (`pkg/envd`, `pkg/execd`, `pkg/sshproto`), protocol-agnostic utilities (`pkg/ratelimit`, `pkg/syncx`, `pkg/tlsmux`, `pkg/output`), and the standalone `enva` module.
- **Layer 1 — Pure Planners & Spec Compilers (zero Kubernetes `client.Client`)**: Pure functions per domain (`workspace`, `environment`, `repository`, `worktree`, `actor`) that validate CR specs against capability matrices, return typed `Rejection{Reason, Message, Retryable}` values (eliminating string-suffix requeue heuristics), compute topology hashes, and compile desired `Pod`, `Job`, `PVC`, and `builder.Config` specs.
- **Layer 2 — Pluggable Provider Interfaces**: Encapsulate every axis of variation behind small, consumer-owned interfaces so concrete implementations can be swapped or extended in parallel:
  - **`TargetPlatform` (OS / Runtime Provider)**: Owns OS capability matrix (`SupportsPVC`, `HotMount`, `Docker`, `LXCFS`, `EnvReplay`, `Services`), workspace spec validation, default image resolution, home storage binding, worktree initializer generation, and Pod compilation (eliminating scattered Linux/Windows/Darwin branches in controllers).
  - **`CredentialProjector`**: Maps each `CredentialType` to both Git checkout auth specs and in-Pod exec credential bundles via a single registry (unifying checkout Jobs, exec projection, and CLI import).
  - **`EnvironmentMaterializer`**: Encapsulates `Clone`, `Image`, and `Replay` eligibility and mount/initializer planning.
  - **`GatewayProtocol` & `sandbox.Protocol`**: Symmetric protocol plugin interfaces on both gateway and sandbox sides for request matching, health checks, authentication dispatch, and upstream port/listener serving.
  - **`ExecutionTargetResolver` & `ProcessTransport`**: Decouples execution target resolution (`Workspace` vs `WorkspaceEnvironment`) and process control transport from the exec controller and runtime.
- **Layer 3 — Thin Control-Flow Reconcilers**: Every `Reconcile` follows a uniform four-stage pipeline — **Observe** (fetch CR and dependencies) → **Plan** (Layer 1 planners + Layer 2 providers) → **Act** (Typed SSA apply / runtime RPC / holdset gates) → **Publish** (status, conditions, and requeue derived from typed outcomes) — keeping top-level reconcilers concise and readable.
- **Layer 4 — Data Plane & In-Pod Runtime**: Separates exec into (a) **environment & PTY initialization** (credential projection, filesystem/symlink setup, OS process/PTY creation) and (b) **streaming pipe & transport** (`ProcessTransport`, `rckube` process table/fan-out, and `sandbox.Host`).

### 2. Third-Party Libraries & Modern Platform Features: Adopt, Promote, Borrow, or Remove

- **Adopt new dependencies**:
  - `github.com/maypok86/otter/v2`: Replace both mutex-guarded 4096-entry `clear(m)` TTL maps in the Data Plane Gateway (auth decision cache and per-IP SSH rate limiter). Chosen over `hashicorp/golang-lru/v2/expirable` because `otter/v2` provides lock-free reads, hierarchical timing-wheel TTLs, and explicit goroutine shutdown compatible with `goleak`.
  - `go.uber.org/goleak` (test-only): Enforce zero leaked goroutines in concurrent packages (`pkg/tlsmux`, `pkg/syncx`, Data Plane Gateway, and `rckube`).
  - `connectrpc.com/otelconnect`: Attach `otelconnect.NewServerInterceptor()` to the `envd` ConnectRPC server for standard RPC semantic-convention spans and metrics.
  - `github.com/failsafe-go/failsafe-go`: Wrap Data Plane Gateway outbound gRPC authentication calls with composed circuit breaker, jittered retry, and timeout policies, and replace hand-rolled unjittered exponential backoff in `rckube` background service restarts.
  - `github.com/sourcegraph/conc`: Standardize structured concurrency across `rc-kube`, `datad/sandbox`, `datad/gateway`, and `pkg/tlsmux` (`conc.WaitGroup` with automatic panic propagation, `conc/pool` for bounded concurrent fan-out, and `conc/panics` for panic-safe in-Pod SSH/SFTP/execd session goroutines instead of hand-rolled `safego` wrappers).
  - `github.com/KimMachineGun/automemlimit`: Automatically configure `GOMEMLIMIT` from container cgroup memory limits in `rc-manager` and `rc-kube` entrypoints to prevent Kubernetes OOMKills.
  - `github.com/coder/websocket`: Replace `github.com/gorilla/websocket` for context-native, concurrent-write-safe WebSocket PTY/exec streaming.
  - `github.com/armon/circbuf` & `github.com/moby/locker`: Bounded ring buffer for capped process output capture and per-key mutex maps where keyed locking is needed.
  - `pgregory.net/rapid` (test-only) & `github.com/Netflix/go-expect` + `github.com/hinshun/vt10x` (test-only): Property-based state-machine testing (for `holdset` CAS transitions, `tlsmux` peeking, and `needy/profile` parsing) and interactive PTY terminal testing (for `rc-kube` PTY and `rcctl attach`).
- **Promote / expand use of libraries & Go/K8s features already available**:
  - `sigs.k8s.io/controller-runtime` Typed Server-Side Apply (`Client.Apply` + `k8s.io/client-go/applyconfigurations/*`): Replace `controllerutil.CreateOrUpdate` and manual RBAC reconciliation helpers across reconcilers.
  - Kubernetes CRD CEL validation (`+kubebuilder:validation:XValidation`): Push cross-field and immutability invariants into CRD schemas so the API server rejects invalid specs at admission time without webhook operational overhead.
  - `k8s.io/component-base/featuregate`: Manage optional alpha/beta runtime capabilities (such as Docker sidecars, hot mounts, and data-plane features) through standard Kubernetes feature gates.
  - `k8s.io/utils/clock` (and `clock/testing`) + Go 1.25 `testing/synctest`: Replace ad-hoc `Now func() time.Time` fields and make concurrent timer/backoff/retention tests instant and deterministic.
  - Go 1.24 `os.Root`: Confine sandbox file-API reads and writes (`envd`, `execd`) against symlink and path-traversal escapes at the OS syscall layer.
  - `github.com/google/go-cmp/cmp` & `rogpeppe/go-internal/testscript` (both already indirect in `go.mod`): Promote `go-cmp` for deep Kubernetes/Protobuf test diffs and adopt `testscript` for declarative file-based `rcctl` CLI golden tests.
  - `k8s.io/client-go/tools/remotecommand`: Upgrade `PodExecutor` from SPDY-only to `NewFallbackExecutor` (WebSocket + SPDY).
  - `k8s.io/apimachinery/pkg/util/validation`: Replace hand-rolled DNS-1123 regular expressions in the Data Plane Gateway.
  - `al.essio.dev/pkg/shellescape`: Replace hand-rolled POSIX single-quote escaping in `rckube` Git SSH helpers.
  - `github.com/samber/lo`: Standardize on `lo.Map`, `lo.Filter`, `lo.FilterMap`, `lo.SliceToMap`, `lo.Ellipsis`, and `lo.Uniq` for functional transforms not covered by Go stdlib, while retiring `lo.CoalesceOrEmpty`, `lo.Contains`, and `lo.ToPtr` in favor of Go stdlib.
  - `github.com/docker/go-units` (or `dustin/go-humanize`): Standardize human-readable byte-size formatting across `rcctl`.
- **Remove dependencies**:
  - Remove direct `k8s.io/kubectl` dependency by replacing its sole QoS classification import with a small self-contained helper in `pkg/k8s/podresize`.
- **Borrow patterns without adding heavy dependencies**:
  - Borrow Charm `wish` handler-chaining middleware (`func(Handler) Handler`) backed by `sourcegraph/conc/panics` to add panic recovery, activity touching, and structured session logging to in-Pod SSH and SFTP servers without importing `wish/v2` TUI dependencies.
  - Borrow E2B's ConnectRPC authentication interceptor pattern to replace per-RPC `validateRPCUser` calls in `envd` with one Connect v2 server interceptor.
  - Optionally adopt `github.com/alibaba/OpenSandbox/sdks/sandbox/go` in conformance/integration tests only.
- **Deferred until trigger**:
  - `github.com/shirou/gopsutil/v4`, `github.com/gofrs/flock`, `github.com/hashicorp/go-reap`, `sigs.k8s.io/e2e-framework`, `sigs.k8s.io/kubectl-validate`, `github.com/samber/oops`, `github.com/grpc-ecosystem/go-grpc-middleware/v2`, `buf.build/go/protovalidate`, `charmbracelet/lipgloss`, `charmbracelet/huh`, and `charmbracelet/fang`: Adopt when their concrete trigger arrives (in-Pod resource telemetry, multi-process local state locking, PID-1 reaping without `tini`, Go-native E2E harness, offline CRD/CEL fixture checks, stack-enriched errors, production gRPC servers, server-owned public Protobuf APIs, or interactive CLI wizards).
- **Architectural constraint**:
  - `go.uber.org/fx` / `dig` must **never** be used in `rcctl` or `rc-kube` due to reflection-based startup overhead; `rc-manager` prefers a zero-reflection static registration table (with `fx` remaining strictly optional for the long-lived manager daemon only).

### 3. Reusable `pkg/` Libraries to Create or Expand

- **`pkg/k8s/reconcilex`** (new): Generic `SerialPatcher` / `PatchStatusOnConflict` (or adopting `fluxcd/pkg/runtime/patch` if version alignment with `k8s.io v0.37` holds cleanly), `FinalizerGuard` (`Ensure` / `HandleDeletion`), and a declarative `ReconcilerRegistration` interface.
- **`pkg/k8s/conditions`** (expand): Add `Set`, `SetOrRemove`, `IsPodReady`, `PodUnschedulable`, and `FindPodCondition` with automatic `ObservedGeneration` handling.
- **`pkg/k8s/volumeclaim`** (expand): Absorb `ActivePodsUsingClaim`, StorageClass expansion and binding-mode checks, and PVC resize/failure condition helpers.
- **`pkg/k8s/podresize`** (new): Promote pure `corev1.Pod` in-place resize and QoS helpers out of the `workspaces` controller package.
- **`pkg/ratelimit`** (new): Protocol-agnostic `ThrottledWriter`, `NewBandwidthLimiter`, `DefaultBandwidthBurst`, and `ExtractClientIP` shared by Gateway HTTP middlewares and SSH proxy channels.
- **`pkg/syncx`** (expand): Add a generic non-blocking `Broadcaster` to unify control-plane and data-plane output fan-out in `rckube`.
- **`pkg/output`** (expand): Add `FormatAge` and generic `PtrOrDash` formatters.

### 4. Internal Module Consolidation & Frameworks

- **Generic `OneShotJobReconciler`**: Evolve the repository one-shot job helper into a complete generic reconciler parameterized by hooks (`Validate`, `AcquireHold`, `BuildJob`, `ReleaseHold`), unifying `RepositoryExec`, `WorktreeExec`, and `RepositorySync` onto one audited at-most-once state machine.
- **Symmetric `internal/datad` layout**:
  - Flatten Gateway HTTP middlewares into `gateway/middlewares` (backed by `pkg/ratelimit`).
  - Split Gateway protocol handlers into `gateway/protocols` (`ssh`, `execd`, `envd`), injecting shared resolver, authenticator, and reverse-proxy interfaces from `gateway` so protocol subpackages never import `gateway` back.
  - Mirror this 1:1 on the sandbox side with `sandbox/protocols` (`ssh`, `execd`, `envd`), `sandbox/middlewares` (HTTP, ConnectRPC, and SSH middleware/interceptor stacks), and a unified `sandbox.Host` + `sandbox.RuntimeEnv` owning SPIFFE mTLS, graceful shutdown, OTel middleware, activity touching, path resolution, and default shell selection.
- **Vertical component ownership & micro/mega-file cleanup**:
  - Retire the horizontal `internal/cli` layer: move `rc-manager` and `rc-kube` startup/options under `cmd/rc-manager` and `cmd/rc-kube`, and move `rcctl` under its own vertical root `internal/rcctl`.
  - Fold `internal/runtimepolicy` into `internal/runtime/platform`; fold tiny single-purpose worktree controller helpers into the worktree reconciler; flatten single-file repository CLI subcommand packages into one `repositories` command package; consolidate `internal/execution` micro-files into four cohesive modules (`runtime`, `kube_runtime`, `activation`, `environment`).
  - Decompose `rckube` supervisor by extracting SSH config fragment management and credential-alias symlink management into dedicated sibling files.
- **Unified `rcctl` command plumbing**: Add `WithCluster`, `NewDeleteCommand`, `WaitUntil`, `WaitDeleted`, `Prompt`, `ParsePositiveSize`, and a shared generic one-shot exec client/command builder so mutating and waiting commands share one consistent path.
- **Go 1.26/1.27 standardization**:
  - Immediately standardize on Go 1.26 `new(expr)`, `cmp.Or`, `slices.Sorted(maps.Keys(...))`, `maps.Clone`, and `strings.Cut`.
  - When `go.mod`, `enva/go.mod`, Dockerfiles, and CI align on Go 1.27, adopt concrete-type generic methods (note: interface methods remain non-generic in Go 1.27) on `pkg/echox` routers, `rcctl` command context, `pkg/k8s/reconcilex`, `pkg/output.Options`, and `k8stest.Env`, along with nested struct-literal field selectors in Kubernetes object builders and tests.

### 5. Metrics-Driven Architecture Governance & Phased Delivery Slices

Track refactoring progress objectively with static architecture and call-graph tools rather than ad-hoc inspection:
- **Package dependency & cut analysis**: `loov/goda` (`InDegree`/`OutDegree`, `cut`, and shared-surface intersection between `rc-manager`, `rc-kube`, and `rcctl`).
- **Whole-program call graphs**: `golang.org/x/tools/cmd/callgraph` (VTA mode) for function-level fan-in/fan-out and call-chain depth, plus `ondrajz/go-callvis` for visual SVG inspection.
- **Cognitive complexity & layer enforcement**: `uudashr/gocognit` to track reduction of top god-functions (for example, shrinking monolithic reconcilers into thin `Observe → Plan → Act → Publish` pipelines), paired with `fe3dback/go-arch-lint` (or `arch-go`) to enforce Layer 0–4 dependency rules in CI.

Execute Phase 2 as five independent, behavior-preserving slices (each landing green on lint and `-race` tests):
- **Slice 0 (Zero-Risk Hardening & Quick Wins)**: `otter/v2`, `goleak`, `otelconnect`, `sourcegraph/conc`, `automemlimit`, `coder/websocket`, `os.Root` confinement for sandbox file endpoints, ConnectRPC auth interceptor, `shellescape`, `remotecommand.NewFallbackExecutor`, and removal of `k8s.io/kubectl`.
- **Slice 1 (K8s Primitives, Providers & One-Shot Job Engine)**: `pkg/k8s/{reconcilex,conditions,volumeclaim,podresize}`, Typed SSA migration, CRD CEL `XValidation`, `k8s.io/utils/clock` + `testing/synctest`, `CredentialProjector` / `TargetPlatform` / `EnvironmentMaterializer` providers, pure Layer 1 planners, and generic `OneShotJobReconciler`.
- **Slice 2 (Data Plane & `rckube` Consolidation)**: Symmetric `gateway/{middlewares,protocols}` and `sandbox/{host,middlewares,protocols}`, `pkg/ratelimit`, `failsafe-go`, `pkg/syncx.Broadcaster`, `armon/circbuf`, and `rckube` supervisor decomposition (credential initialization vs. streaming transport).
- **Slice 3 (Vertical Layout, `rcctl` Plumbing & Test Harness)**: Retire `internal/cli`, collapse micro-packages, unify `rcctl` command/wait/prompt plumbing, add `internal/testutil/k8stest` + `go-cmp` + `rapid` + `testscript` + PTY `go-expect`/`vt10x` tests, add `goda`/`gocognit`/layer-lint checks, and adopt Go 1.27 generic methods once CI/Dockerfiles align.
- **Slice 4 (Optional)**: Retire legacy Lease compatibility shims once no pre-`holdset` Leases remain in live clusters.

## Testing Decisions

Tests must verify **external, observable behavior at the highest existing seam** rather than internal helper implementation details, introducing no new test-only seams beyond standard `k8s.io/utils/clock.PassiveClock` injection and shared fake-client fixtures:

1. **Control-Plane Reconciler Seam**: Drive `Reconcile(ctx, req)` against fake clients and `envtest` for `Repository`, `RepositorySync`, `RepositoryExec`, `Worktree`, `WorktreeExec`, `Workspace`, `WorkspaceEnvironment`, `WorkspaceExec`, and `Actor`, asserting observable Status, Conditions, Finalizers, and created/patched Pods, Jobs, and PVCs. Use `k8s.io/utils/clock/testing.FakeClock` for deterministic retention/backoff transitions and `google/go-cmp` for deep spec/status diffs. Prior art: existing controller unit and `envtest` suites under `internal/controllers`.
2. **Data Plane & Sandbox Protocol Seam**: Drive real HTTP, ConnectRPC, WebSocket, and SSH/SFTP clients over in-memory mTLS listeners through `gateway` into `sandbox`, asserting fail-closed auth, circuit-breaker behavior, bounded LRU/TTL eviction, bandwidth throttling, RPC OTel spans, and panic survival of `rc-kube` on faulty SSH/SFTP sessions. Enforce zero goroutine leaks on shutdown via `go.uber.org/goleak`. Prior art: existing gateway and sandbox protocol integration tests.
3. **CLI Command Seam**: Execute Cobra commands via `ExecuteContext` against a shared `k8stest` fake client and in-memory `stdin`/`stdout`/`stderr` buffers, verifying flag validation, confirmation prompts, polling outcomes, and table/JSON/YAML output. Prior art: existing `rcctl` command test suites.
4. **Architecture & Contract Seam**: Enforce binary dependency boundaries (`TestPackageImportBoundaries`), zero `pkg/ -> internal/` imports, absence of `k8s.io/kubectl`, zero unexpected CRD/RBAC diffs (`make manifests generate`), and zero linter diagnostics (`make lint`) across both root and `enva` modules.

## Out of Scope

- Breaking changes to CRD API groups, versions, field names, or external wire protocols (`envd`, `execd`, `ssh`, `needy`, `enva`).
- Splitting `rc-manager`, `rc-kube`, and `rcctl` into separate Go modules.
- Rewriting runner-Pod Git shell scripts into `go-git` (real `git` in runner Pods is required for CSI clones, submodules, and parallel checkout).
- Adopting reflection-based DI (`go.uber.org/fx` / `dig`) in `rcctl` or `rc-kube`.
- Adding OpenSandbox Jupyter `/code` endpoints or TUI wizards (`lipgloss` / `huh`).
- Removing legacy Lease compatibility shims without explicit confirmation that live clusters have completed migration (deferred to optional Slice 4).

## Further Notes

- Before enabling Go 1.27 syntax (concrete-type generic methods and nested struct-literal field selectors) in Slice 3, confirm that all container image Dockerfiles and CI workflows are bumped from Go 1.26 to Go 1.27 alongside `go.mod` and `enva/go.mod`.
- Because `pkg/ratelimit` and `pkg/k8s/*` live under `pkg/`, they must remain self-contained, free of `internal/` imports, and covered by `-race` unit tests per repository conventions.
