# Package Architecture, Security Hardening, and Simplification Roadmap

> **Migration notice (2026-12-25):** the `internal/` package paths below predate the
> process-zone restructure. `internal/runtime/platform` is now `internal/k8s/podspec`,
> `internal/runtime/rckube` is `internal/rckube/supervisor` (with `shell`, `editsession`,
> and `install` split out), `internal/execution` is `internal/common/process` and
> `internal/k8s/podexec`, `internal/lifecycle` is `internal/common/lifecycle` and
> `internal/rckube/actions`, `internal/storagearchive` is `internal/objects/workspaces/archive`,
> `internal/repositoryaccess` and `internal/worktrees` are under `internal/objects/repositories/`,
> and the Pod-side protocol servers are `internal/datad/{envdserver,execdserver,sshserver,deviceserver}`.
> See the AGENTS.md project structure for the current layout.

Status: **Phase 1 Implemented** (package boundaries, CRD/controller symmetry, security hardening, and strict linting); **Phase 2 Proposed** (ecosystem adoption, vertical consolidation, and duplicated-pattern simplification).

---

## 1. Context & Problem Statement

`rc` ships three Go binaries from the root module (`rc-manager`, `rc-kube`, `rcctl`) plus a separate, extractable Go module (`enva/`, wired via `go.work`). Organic growth created four structural issues verified by import-graph analysis and static audits:

1. **Cross-binary dependency leaks**: `rc-manager` transitively imported the in-pod daemon runtime (`rckube` and `osprocess`) solely because `internal/datad/gateway` borrowed SSH constants and key helpers from `internal/datad/sandbox/protocol/ssh`.
2. **Asymmetric API / controller / `cmd/` boundaries**:
   - `cmd/main.go` sat bare at `cmd/` root while `cmd/rc-kube` and `cmd/rcctl` lived in per-binary directories.
   - `apis/kubernetes/v1alpha1` (`Credential`, `AgentCredential`) was asymmetric with `repositories/v1alpha1` and `workspaces/v1alpha1`.
   - Pure K8s/stdlib primitives (`conditions`, `holdset`, `volumeclaim`, `filecopy`) lived inside `internal/` while `rc`-specific manager metrics lived in `pkg/metrics`.
3. **Security & API debt**:
   - Default `rc-workspace` Role granted overly broad `secrets` CRUD and credential write permissions.
   - `internal/datad/gateway/auth.go` silently fell back to plaintext gRPC when no CA file was configured.
   - `internal/runtime/platform/build_pod.go` dropped capability hardening when building root `SecurityContext` and lacked optional `RuntimeClassName` support.
4. **Post-refactor duplication & flat-file sprawl** (addressed in Phase 2):
   - Repeated K8s controller boilerplate (41 status retry-on-conflict loops, 81 condition checks, 4 PVC-in-use Pod scans, 3 copy-pasted one-shot Job state machines).
   - Repeated in-Pod protocol server plumbing (`envd` vs `execd` vs `ssh`), duplicated gateway bandwidth/rate-limit shaping, and 12 repeated `rcctl` polling loops.

---

## 2. Phase 1: Landed Architecture & Hardening (Current State)

### 2.1 Committed Directory Layout

```text
apis/kubernetes/
  configs/v1alpha1/            # Credential, AgentCredential (symmetric with other groups; zero CRD diff)
  repositories/v1alpha1/       # Repository, RepositorySync, RepositoryExec, Worktree, WorktreeExec
  workspaces/v1alpha1/         # Workspace, WorkspaceEnvironment, WorkspaceExec, Actor

cmd/
  rc-manager/                  # Control plane + Data Plane Gateway entry + boundaries_test.go
  rc-kube/                     # In-Pod runtime daemon entry
  rcctl/                       # CLI entry

pkg/                           # Self-contained, zero-internal-import reusable libraries
  k8s/{conditions,holdset,volumeclaim}
  sshproto/                    # Shared mTLS SSH constants & key helpers (severs manager -> rckube leak)
  filecopy/                    # Stdlib tar-stream copy utilities
  apierrors/, echox/, envd/, execd/, needy/, output/, pki/, syncx/, telemetry/, tlsmux/, utils/

internal/
  controllers/                 # Control-plane reconcilers split by API/domain group
    configs/                   # Credential, AgentCredential
    needy/                     # Actor, NeedyNamespace
    repositories/              # Repository, RepositorySync, RepositoryExec, Worktree, WorktreeExec
    workspaces/                # Workspace, WorkspaceRetention, WorkspaceEnvironment, WorkspaceExec
  datad/                       # Data Plane Gateway (manager) and sandbox protocol servers (rc-kube)
  runtime/                     # Pod spec builders (platform, native) & in-pod daemon (rckube, osprocess)
  cli/                         # Binary-specific CLI commands, flags, and rcctl-only clients
  worktrees/                   # Merged Worktree ownership, bootstrap, and storage planning
  execution/                   # Workspace execution runtime, activation, and service specs
  metrics/                     # Manager-only OpenTelemetry metrics (moved out of pkg/)
  lifecycle/, repositoryaccess/, runtimepolicy/, version/, workspaceadmission/
```

### 2.2 Enforced Boundaries, Security & Linting

- **Import boundary guard (`cmd/rc-manager/boundaries_test.go`)**: Verifies `rc-manager` never imports `rckube`, `osprocess`, `datad/sandbox`, or `rcctl`; `rc-kube` never imports `controllers`, `gateway`, or `rcctl`; and `pkg/...` never imports `internal/...`.
- **Security hardening**:
  - Narrowed default `rc-workspace` Role (`secrets: [create]`, `credentials`/`agentcredentials: [get, list]`).
  - `gateway/auth.go` fails closed unless SPIFFE mTLS, a CA file, or explicit `--auth-grpc-insecure` / `WithAuthInsecure(true)` is configured.
  - `build_pod.go` preserves minimal Linux capabilities (`Drop: ALL`, `Add: CHOWN/DAC_OVERRIDE/FOWNER/SETUID/SETGID`) and supports optional `RuntimeClassName`.
- **Strict linting (`.golangci.yml`)**: Switched to `default: all` (disabling `lll` and high-noise rules), enabling `wsl_v5`, `importas` (enforcing `corev1`, `metav1`, `apierrors`, and `*v1alpha1` aliases), `decorder`, `embeddedstructfieldcheck`, `exhaustive`, `funcorder`, `gochecknoinits`, `gochecksumtype`, `noinlineerr`, `tagalign`, `tagliatelle`, `inamedparam`, `nonamedreturns`, `nestif`, `noctx`, `tparallel`, `paralleltest`, `varnamelen`, `wrapcheck`, and `gosmopolitan`.

---

## 3. Phase 2: Repository Evolution Direction

The next phase evolves `rc` from flat imperative packages toward **Kubernetes-style vertical component ownership**, **modern Go 1.27 + `controller-runtime` idioms**, and **targeted battle-tested libraries**:

1. **Vertical component ownership (aligning with `kubernetes/kubernetes`)**:
   - Eliminate the cross-cutting `internal/cli/` layer: move binary startup/options alongside `cmd/rc-manager/` and `cmd/rc-kube/`, and give `rcctl` its own vertical root `internal/rcctl/`.
   - Collapse tiny 1-file packages (`internal/runtimepolicy` into `internal/runtime/platform`; `worktree_rbac.go`/`worktree_watch.go` into `worktree_controller.go`; 14 micro-files in `internal/execution/` into 4 cohesive files).
   - Mirror `internal/datad/gateway/` and `internal/datad/sandbox/` symmetrically around `middlewares/` and `protocols/{ssh,execd,envd}/`:
     - Flatten `gateway/echo/middlewares/` into `gateway/middlewares/` (delegating rate-limit & bandwidth primitives to `pkg/ratelimit/`).
     - Split `gateway/protocols/{ssh,execd,envd}/` to mirror `sandbox/protocols/{ssh,execd,envd}/` 1:1 (injecting shared resolver/auth/proxy interfaces from `gateway/` so `protocols/*` never import `gateway` back).
     - Centralize sandbox cross-cutting plumbing under `sandbox/host.go`, `sandbox/runtime_env.go`, and `sandbox/middlewares/{http,connect,ssh}.go`.
   - Keep `pkg/` strictly for domain-agnostic, zero-`internal`-import libraries (`pkg/k8s/*`, `pkg/ratelimit`, `pkg/syncx`, `pkg/output`, `pkg/echox`, etc.).
2. **Zero-reflection cold start for CLI & in-Pod daemon**:
   - `rcctl` and `rc-kube` must stay free of reflection-based DI containers (do **not** use `go.uber.org/fx` / `dig` in CLI or in-Pod PID 1).
   - `cmd/rc-manager` should use a lightweight declarative `ReconcilerRegistration` table (or `fx` strictly scoped to the long-lived manager daemon if needed later).
3. **Modern Go 1.27 & `controller-runtime` v0.25+ idioms**:
   - **Typed Server-Side Apply (`r.Client.Apply` + `applyconfigurations/*`)**: Replace `controllerutil.CreateOrUpdate` and manual RBAC reconcile helpers without adding third-party SSA dependencies or `unstructured` conversions.
   - **Go 1.26/1.27 stdlib**: Standardize on `new(expr)` (replacing temp-var pointer boxing and mixed `ptr.To`/`lo.ToPtr`), `cmp.Or` (replacing `*OrDefault` / `lo.CoalesceOrEmpty`), `slices.Sorted(maps.Keys(...))`, and `k8s.io/utils/clock.PassiveClock`.
   - **Go 1.27 concrete-type generic methods & nested struct literal selectors** (once `go.mod`, Dockerfiles, and CI align on Go 1.27): Unlock fluent typed methods on `pkg/echox` routers, `rcctl` `command.Context` (`Get[T]`, `WaitUntil[T]`, `Delete[T]`), `pkg/k8s/reconcilex` (`PatchStatus[T]`), `pkg/output.Options`, and `internal/testutil/k8stest.Env`.
4. **Selective ecosystem library adoption (replace hand-rolled infra, skip bloat)**:
   - **Adopt**: `github.com/maypok86/otter/v2` (lock-free TTL/LRU cache with clean shutdown, fixing 4096 `clear()` cliff-eviction in gateway auth & IP rate limiting), `go.uber.org/goleak` (test-only goroutine leak checks in `tlsmux`, `syncx`, `gateway`, `rckube`), `connectrpc.com/otelconnect` (RPC-level OTel spans for `envd`), `github.com/google/go-cmp/cmp` (promote indirect dep for K8s/Protobuf test diffs), `github.com/failsafe-go/failsafe-go` (circuit breaker + jittered retry for gateway gRPC auth and service restarts).
   - **Remove**: `k8s.io/kubectl` direct dependency (currently imported only for a single QoS helper in `pod_resize.go`).
   - **Borrow pattern (no heavy dep)**: OpenSandbox `safego` + Charm `wish`-style middleware chain in `internal/datad/sandbox/protocol/ssh` (panic recovery + `supervisor.Touch` + logging inside PID-1 `rc-kube`), and E2B-style ConnectRPC auth interceptor in `envd`.

---

## 4. Post-Refactor Duplicated Pattern Backlog

The table below catalogs the concrete duplicated patterns remaining after Phase 1, grouped into independent, reviewable follow-up slices.

### 4.1 Control Plane & Kubernetes Plumbing

| Duplicated Pattern | Current Spread | Target Simplification |
| --- | --- | --- |
| `RetryOnConflict` → `Get` → `DeepCopy` → `Status().Patch` | **41 sites** across `repositories/` (12), `workspaces/` (24), `needy/` (5) | `pkg/k8s/reconcilex` `SerialPatcher[T]` / `PatchStatusOnConflict[T]` (or `fluxcd/pkg/runtime/patch`) |
| Finalizer add / deletion-gate / remove boilerplate | **7 controller files** (~250 LOC) | `pkg/k8s/reconcilex` `FinalizerGuard[T]` |
| Manual `metav1.Condition` + `ObservedGeneration` & Pod/Job/PVC condition scans | **81 sites** across 16 files (`pkg/k8s/conditions` only used by 2 files) | Expand `pkg/k8s/conditions` (`Set`, `SetOrRemove`, `IsPodReady`, `PodUnschedulable`, `FindPodCondition`) |
| Active Pod scanning for a PVC (`ActivePodsUsingClaim`) | **4 copies** (`worktree_cleanup.go`, `holders.go`, `repositoryaccess/access.go`, `worktree_admission.go`) | Consolidate into `pkg/k8s/volumeclaim.ActivePodsUsingClaim` |
| StorageClass probing & PVC resize observation | Split between `repositories/worktree_controller.go` and `workspaces/pvc_{binding,resize,failure}.go` | Consolidate into `pkg/k8s/volumeclaim` |
| Pod in-place resize + `k8s.io/kubectl` QoS import | `workspaces/pod_resize.go` (256 LOC) | Promote to `pkg/k8s/podresize` and drop `k8s.io/kubectl` |
| One-shot `batchv1.Job` 10-step state machine | **3 copies** (`repositoryexec`, `worktreeexec`, `repositorysync` — ~1,145 LOC) | Generic `OneShotJobReconciler[T]` (~500 LOC) + shared `buildExecJob` |
| Manual `CreateOrUpdate` & RBAC reconcile loops | 11 `CreateOrUpdate` sites + `workspace_controller.go` RBAC helpers | Native `controller-runtime` Typed SSA (`r.Client.Apply`) |
| Legacy Lease/annotation compatibility shims | **~400 LOC** across 5 files (`worktrees/legacy.go`, `holders.go`, `worktree_cleanup.go`, `worktree_admission.go`) | Retire once no pre-`holdset` Leases exist, or isolate behind one version-gated adapter |

### 4.2 Data Plane, `rckube`, CLI & Testing

| Duplicated Pattern | Current Spread | Target Simplification |
| --- | --- | --- |
| 4096-entry TTL map with full `clear(m)` cliff-eviction | `gateway/auth.go` and `gateway/ratelimit.go` | Replace both with `maypok86/otter/v2` |
| 64KiB–4MiB chunked bandwidth shaping & client IP extraction | `gateway/ratelimit.go` (SSH) and `gateway/echo/middlewares/bandwidth.go` + `ratelimit.go` (HTTP) | Extract `pkg/ratelimit` (`ThrottledWriter`, `NewBandwidthLimiter`, `ExtractClientIP`) |
| In-Pod SPIFFE mTLS server, graceful shutdown, `activityMiddleware`, `resolvePath`, shell selection | `envd/connectrpc/server.go`, `execd/http/server.go`, `ssh/server.go`, `serve_dataplane.go` | Unified `internal/datad/sandbox` `Host` / `RuntimeEnv` / `Protocol` |
| Dual non-blocking pub/sub fan-out + oversized `supervisor.go` | `rckube/supervisor.go` (1,477 LOC) + `dataplane.go` (465 LOC) | Generic `pkg/syncx.Broadcaster[T]`; split SSH config & credential alias helpers out of `supervisor.go` |
| `rcctl` `cluster.Connect` (29×), `wait.PollUntilContextCancel` (12×), `waitWorkspaceReady` (2×), `parseSize` (3×), TTY confirmation (3×), age/byte formatting (5+×) | Across `internal/cli/rcctl/commands/*` and `repositories/*` | `command.WithCluster`, `command.WaitUntil[T]`, `command.Prompt`, `command.ParsePositiveSize`, `pkg/output.FormatAge` / `PtrOrDash[T]` |
| `Now func() time.Time` (9 prod files) & `runtime.NewScheme()` (193×) / `fake.NewClientBuilder()` (67 test files) | Across `controllers/`, `gateway/`, `rcctl/`, and tests | Standardize on `k8s.io/utils/clock.PassiveClock` + `internal/testutil/k8stest` + `google/go-cmp` |
| Pointer temp-vars (35+×), `*OrDefault` (30+×), manual map-key sort/clone/projection loops (35+×) | Across `internal/` and `pkg/` | Go 1.26 `new(expr)`, `cmp.Or`, `slices.Sorted(maps.Keys(...))`, `maps.Clone`, `samber/lo` |

---

## 5. Recommended Execution Slices (Phase 2)

1. **Slice 0 (Zero-Risk Hardening & Quick Wins)**: Adopt `otter/v2`, `goleak`, `otelconnect`, ConnectRPC auth interceptor, SSH/SFTP `safego` panic recovery, `shellescape.Quote` in `git_ssh.go`, `remotecommand.NewFallbackExecutor`, and remove `k8s.io/kubectl`.
2. **Slice 1 (K8s Control-Plane Primitives & One-Shot Job Engine)**: Extract `pkg/k8s/{reconcilex,conditions,volumeclaim,podresize}`, adopt Typed SSA and `k8s.io/utils/clock`, and unify `OneShotJobReconciler[T]`.
3. **Slice 2 (Data Plane & `rckube` Consolidation)**: Introduce `sandbox.Host` + `sandbox/middlewares/{http,connect,ssh}.go`, flatten `gateway/middlewares/` and split `gateway/protocols/{ssh,execd,envd}/` (mirroring `sandbox/protocols/{ssh,execd,envd}/`), extract `pkg/ratelimit`, add `failsafe-go` for gateway auth / service restarts, add `pkg/syncx.Broadcaster[T]`, and decompose `supervisor.go`.
4. **Slice 3 (K8s Vertical Layout, `rcctl` Plumbing & Test Harness)**: Retire `internal/cli/`, collapse micro-packages (`runtimepolicy`, `execution`, `commands/repositories`), add `command.WithCluster`/`WaitUntil[T]` and `internal/testutil/k8stest` + `go-cmp`, and upgrade to Go 1.27 generic methods where aligned with CI/Dockerfiles.
5. **Slice 4 (Optional)**: Retire legacy Lease shims (~400 LOC) once upgrade windows close.
