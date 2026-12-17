# Workspaces Control Plane — Go Ecosystem Scouting & Dependency Verdict

> **Scope**: Evidence-based scouting of Go 1.27.4 stdlib, existing `go.mod` direct/indirect dependencies, and peer Go Kubernetes operators (`cloudnative-pg`, `cluster-api`, `envoyproxy/gateway`, `kubevirt`, `openkruise`, `fluxcd`, `kubernetes-sigs/agent-sandbox`) for the `internal/controllers/workspaces/` refactoring.
> **Companion docs**: [Formal Spec](2026-12-18-workspaces-controller-refactor-spec.md) | [Architecture Design](2026-12-18-workspaces-controller-refactor-design.md)

---

## 1. Key Takeaway: Zero New External Runtime Dependencies Needed (and 2 Can Be Removed)

`rc` already runs **Go 1.27.4** with `sigs.k8s.io/controller-runtime v0.25.3`, `k8s.io/* v0.37.4`, `pkg/k8s/reconcilex`, `cel-go`, `otter/v2`, `failsafe-go`, `doublestar/v4`, `goleak`, and `k8s.io/component-helpers`.

Scouting peer manifests and local call sites shows:
- **No new third-party runtime framework is needed** for controller patching, layered config merging, or feature orchestration—in fact, third-party patch/DI/config frameworks are actively avoided by mature K8s operators outside their own ecosystems.
- **3 existing direct dependencies in `go.mod` can be removed** because stdlib or explicit code replaces them cleanly:
  1. `dario.cat/mergo v1.0.2` (1 call site in `internal/managerconfig/defaults.go:392` — forces JSON round-trip + custom reflect transformer + swallows errors).
  2. `github.com/sourcegraph/conc v0.3.0` (1 call site in `internal/datad/sandbox/protocol/ssh/server.go:139` — a 5-line `panics.Catcher` trivially replaced by `defer recover()`).
  3. `github.com/google/uuid v1.6.0` — superseded by Go 1.27's new stdlib `import "uuid"` (RFC 9562 `New`, `NewV4`, `NewV7`, `Parse`).
- **The highest leverage comes from adopting what we already ship**: `pkg/k8s/reconcilex` (upgraded with Go 1.27 generic methods), `pkg/k8s/conditions`, `pkg/k8s/volumeclaim`, `controller-runtime` (`client.IgnoreNotFound`, `client.IgnoreAlreadyExists`), and **Go 1.27 stdlib** (`Generic Methods`, struct literal field selectors, `new(expr)`, `cmp.Or`, `errors.AsType[T]`, `uuid`, `encoding/json/v2`, `testing/synctest` + `httptest.NewTestServer`, `runtime/pprof` `goroutineleak`).

---

## 2. Three-Tier Decision Matrix (by Problem Domain)

### Domain 1: K8s Controller Patching, Conditions, SSA & Reconcile Orchestration

| Candidate | Peer Consensus | Verdict | Required Detail (Integration Seam / Trigger / Footgun) |
| --- | --- | --- | --- |
| **`pkg/k8s/reconcilex` + `sigs.k8s.io/controller-runtime` (`v0.25.3`)** | Universal baseline across CNPG, Envoy Gateway, OpenKruise, agent-sandbox | **Adopt Now** | **Seam**: Standardize all 5 reconcilers in `internal/controllers/workspaces/` onto `reconcilex.Runner[T]` + `Scope[T]` (`Flush`/`Checkpoint`) + `Kube` (`GetLive`/`EnsureOwned`/`DeleteIfExists`). Replace 30 hand-rolled `!IsNotFound` and 3 `!IsAlreadyExists` with `client.IgnoreNotFound`/`client.IgnoreAlreadyExists`. Add `Scope.RequeueAfter(d)` (~25 LOC). Use `client.Apply` (SSA) only when multiple controllers/users own disjoint fields on a shared object. |
| **`k8s.io/component-helpers` (`v0.37.4`, direct)** | Selective (math only: OpenKruise, KubeVirt) | **Adopt Now (scoped)** | **Seam**: Keep strictly for Pod resource math (`k8s.io/component-helpers/resource`) in `pod_resize.go` / `pkg/k8s/podresize`. Not a patching/orchestration library. |
| **`github.com/fluxcd/pkg/runtime/patch`** | Flux-only; absent in CNPG, Envoy, OpenKruise, KubeVirt, CAPI | **Trap / Avoid** | **Footgun**: Duplicates ~90% of `pkg/k8s/reconcilex.Scope[T]`, introduces Flux `kstatus`/meta conventions, and creates `controller-runtime` version-pin lock-in against `v0.25.3`. |
| **`sigs.k8s.io/cluster-api/util/patch`** | CAPI-only; absent in non-CAPI operators | **Trap / Avoid** | **Footgun**: Lives inside monolithic `sigs.k8s.io/cluster-api`, pulling CAPI condition schemas and pinned K8s versions while duplicating `reconcilex.Scope[T]`. |

### Domain 2: Layered Config Merging, Feature Gating & Controller Wiring

| Candidate | Peer Consensus | Verdict | Required Detail (Integration Seam / Trigger / Footgun) |
| --- | --- | --- | --- |
| **Explicit typed Go merge (`cmp.Or`) + `internal/managerconfig.Store`** | Dominant across CNPG, Envoy Gateway, OpenKruise, KubeVirt, CAPI, agent-sandbox | **Adopt Now** | **Seam**: Extend explicit typed `merge*` helpers (already used in `internal/managerconfig/load.go`) to `DefaultsConfig` in `internal/managerconfig/defaults.go`. Wrap `Store.Current()` behind `internal/workspacemodel.ConfigSnapshot` + `Resolver` so all 5 reconcilers consume one immutable snapshot per reconcile. |
| **`k8s.io/component-base/featuregate` (`v0.37.4`, indirect)** | Strong K8s-native consensus for CLI Alpha/Beta/GA gates (CAPI, OpenKruise, Kubebuilder) | **Defer Until Trigger** | **Trigger**: Promote from indirect to direct when `cmd/rc-manager` introduces K8s-standard `--feature-gates=Foo=true` CLI flags requiring Alpha→Beta→GA deprecation enforcement. Keep `internal/managerconfig/rollout.go` for dynamic per-Workspace CEL/percentage rollouts. |
| **`github.com/knadh/koanf/v2`** | Absent in K8s operators | **Defer Until Trigger** | **Trigger**: Only consider for `rcctl` or a non-K8s daemon if it needs >3 heterogeneous config backends (TOML/Vault/Consul/env) without K8s `apimachinery` types (`metav1.Duration`, `resource.Quantity`). |
| **`dario.cat/mergo` (`v1.0.2`, direct)** | Avoided by modern K8s operators | **Trap / Avoid (Remove)** | **Footgun**: Only 1 call site (`internal/managerconfig/defaults.go:392`); mishandles `*bool` pointing to `false`, forces a JSON round-trip to prevent pointer aliasing, silently ignores merge errors, and relies on reflection. Replace with explicit typed merge and remove from `go.mod`. |
| **`github.com/spf13/viper`** | Avoided across all 7 peer operators | **Trap / Avoid** | **Footgun**: Heavy transitive tree, global singleton anti-pattern, case-insensitive key flattening that corrupts K8s label/annotation keys, poor fit with `sigs.k8s.io/yaml`. |
| **`github.com/open-feature/go-sdk`** | Absent in K8s control-plane operators | **Trap / Avoid** | **Footgun**: Built for external SaaS/network flag providers; network calls inside reconcile loops violate determinism and add latency. `managerconfig.Rollouts` already provides deterministic CEL/bucketed evaluation from ConfigMap. |
| **`go.uber.org/fx`** | Absent across all 7 peer K8s operators | **Trap / Avoid** | **Footgun**: Conflicts with `controller-runtime`'s `ctrl.Manager` lifecycle (leader election, cache sync, shutdown order), breaks `+kubebuilder:scaffold` ergonomics, and turns compile-time wiring errors into runtime `dig` panics. Keep explicit `reconcilex.RegisterAll` in `cmd/rc-manager`. |

### Domain 3: Bounded Caching, Backoff & Resilience

| Candidate | Peer Consensus / `rc` Baseline | Verdict | Required Detail (Integration Seam / Trigger / Footgun) |
| --- | --- | --- | --- |
| **Stdlib `sync.RWMutex` + bounded `map`** | Already in `internal/managerconfig/cel.go` (`celProgramCache`, max 512) | **Adopt Now** | **Seam**: Keep for low-cardinality read-mostly controller caches (`celProgramCache`). Zero goroutines, zero allocations on hit, `goleak`- and `synctest`-safe. |
| **`github.com/maypok86/otter/v2` (`v2.4.0`, direct)** | Already in `internal/datad/gateway/{auth,ratelimit}.go` | **Adopt Now (gateway/hot caches only) / Trap for tiny globals** | **Seam**: Keep in `internal/datad/gateway/` paired with `funcClock` (`Tick() == nil`) or explicit `StopAllGoroutines()`. **Footgun**: Has no `Close()`; default clock spawns a background ticker goroutine that trips `goleak` and hangs `testing/synctest` bubbles. Never use for package-global `celProgramCache`. |
| **`github.com/hashicorp/golang-lru/v2`** | Widely used when true LRU without goroutines is needed | **Defer Until Trigger** | **Trigger**: Adopt only if `celProgramCache` (or a new controller cache) experiences thrashing from full-map `clear()` beyond 512 distinct keys and needs O(1) true LRU with zero background goroutines. |
| **`k8s.io/client-go/util/flowcontrol` (`Backoff`)** | Already in `client-go v0.37.4` | **Defer Until Trigger** | **Trigger**: Keep `internal/workspaceadmission.admissionRetries` (75 clean LOC returning exact remaining `RequeueAfter`). Switch to `flowcontrol.Backoff` only if a 3rd controller package needs per-key exponential backoff + GC. |
| **`github.com/failsafe-go/failsafe-go` (`v0.9.8`, direct)** | Already in `gateway/auth.go` and `rckube/services.go` | **Adopt Now (blocking RPCs/services) / Trap for controllers & S3** | **Footgun**: Blocks the calling goroutine during backoff—never use in K8s reconcilers (must return `ctrl.Result{RequeueAfter}`). Also **never** wrap `aws-sdk-go-v2` S3/STS calls in `internal/storagearchive/`, which already have adaptive retry middleware (causes multiplicative retry storms). |
| **`github.com/cenkalti/backoff/v7` (indirect)** | Overlaps `failsafe-go` | **Trap / Avoid** | **Footgun**: Do not promote to direct; 100% redundant with `failsafe-go/retrypolicy` (blocking) and `flowcontrol.Backoff` (stateful). |

### Domain 4: Go 1.27 Stdlib Modernization, Glob Matching, Concurrency & Testing

| Candidate | Peer Consensus / `rc` Baseline | Verdict | Required Detail (Integration Seam / Trigger / Footgun) |
| --- | --- | --- | --- |
| **Go 1.27 stdlib (`new(expr)`, `cmp.Or`, `errors.AsType[T]`, `slices`/`maps`, `errors.Join`, `sync.WaitGroup.Go`)** | Universal modern Go baseline | **Adopt Now** | **Seam**: Delete the 3 duplicate `boolPointer` helpers (`workspace_controller.go:2183`, `rcctl/...`) and replace `lo.ToPtr`/new `ptr.To` sites with `new(expr)` (keep `k8s.io/utils/ptr.Deref` for nil-safe deref). Replace remaining `errors.As` in `pkg/k8s/volumeclaim/claim.go` with `errors.AsType[T]`. Prefer `cmp.Or`, `slices.ContainsFunc`, `maps.*` in touched code; retain `samber/lo` only for `lo.Map`/`lo.Filter`/`lo.Uniq`. |
| **`testing/synctest` + `httptest.NewTestServer` (Go 1.25–1.27 stdlib)** | Growing standard for deterministic timer/concurrency/HTTP tests | **Adopt Now (pure-Go & in-memory HTTP unit tests)** | **Seam**: Adopt `synctest.Test`, `synctest.Sleep`, and `httptest.NewTestServer` for pure-Go backoff/timer/concurrency/HTTP unit tests (`internal/workspaceadmission`, `pkg/syncx`, `internal/runtime/rckube/services_test.go`, `internal/datad/gateway`). **Trap / Avoid** for envtest, real TCP sockets, or subprocess tests (non-durable blocking). |
| **Go 1.27 Generic Methods (`golang/go#77273`) & Struct Literal Field Selectors (`golang/go#9859`)** | Shipped default in Go 1.27 (verified on `go1.27.5`) | **Adopt Now** | **Seam**: Add type-safe generic methods directly on concrete `reconcilex.Kube` and `reconcilex.Scope[T]` (`kube.GetLive[*corev1.Pod](ctx, key)`, `scope.Adopt(ctx, pod, mutate)`, `kube.AwaitDeleted[*batchv1.Job](ctx, key)`). Note: generic methods cannot satisfy interface methods—keep receivers concrete. Use `go fix` (`embedlit`, `atomictypes`) to modernize K8s object literals. |
| **Stdlib `import "uuid"` (Go 1.27) vs `github.com/google/uuid`** | New RFC 9562 stdlib package (`New`, `NewV4`, `NewV7`, `Parse`) | **Adopt Now (Remove `google/uuid`)** | **Seam**: Migrate standard UUID generation/parsing to stdlib `uuid` (and use time-sortable `uuid.NewV7()` for execution/build/snapshot IDs), then drop `github.com/google/uuid` from `go.mod`. |
| **`encoding/json/v2` & `encoding/json/jsontext` (Go 1.27)** | Graduated to stable in Go 1.27 | **Adopt Now (incremental)** | **Seam**: Use v2 for strict JSON decoding/canonical encoding in `pkg/utils/digest`, `envspec`, and `managerconfig` where duplicate-key rejection, strict UTF-8, or functional options add safety. |
| **`runtime/pprof` `goroutineleak` profile (Go 1.27 GA) & `net/http` `ConnectionState()` ALPN** | GA in Go 1.27 | **Adopt Now (follow-up slices)** | **Seam**: Expose `/debug/pprof/goroutineleak` on `rc-manager` and `rc-kube` for GC-backed leak detection; leverage `net/http`'s new `ConnectionState() tls.ConnectionState` ALPN support to simplify `pkg/tlsmux`'s `PeekedConn` HTTP/2 workaround. |
| **`github.com/goccy/go-yaml` & `github.com/danielgtaylor/huma/v2`** | High-signal 2025–2026 Go ecosystem projects | **Defer Until Trigger** | **Trigger**: Adopt `goccy/go-yaml` only if CLI/`envspec` needs line/column diagnostics or AST/YAMLPath edits (keep `sigs.k8s.io/yaml` for K8s CRDs); adopt `huma/v2` only if an OpenAPI 3.1 REST surface outgrows `pkg/echox` + `connectrpc`. |
| **Stdlib `path.Match` vs `github.com/bmatcuk/doublestar/v4` (`v4.10.7`, direct)** | Both already used in `rc` | **Adopt Now (split by domain)** | **Seam**: Keep `path.Match` for flat K8s names (`RuntimeDefinition`, `managerconfig/rollout.go` — matches CRD doc contract). Keep `doublestar/v4` strictly for recursive filesystem globs (`rckube/session_ignore.go`, `pkg/execd`). **Defer** switching namespace globs to `doublestar` until CRD explicitly adds `{a,b}` brace alternation. |
| **`go.uber.org/goleak` (`v1.3.0`, direct)** | Already in 5 test files | **Adopt Now (scoped)** | **Seam**: Keep `goleak.VerifyTestMain(m)` for network/daemon packages (`pkg/tlsmux`, `pkg/syncx`, `internal/datad/gateway`, `rckube`). Prefer `testing/synctest` for new pure-Go concurrent unit tests so tests keep `t.Parallel()` without global HTTP/2 ignore lists. |
| **`github.com/google/go-cmp/cmp` (`v0.7.0`, indirect)** | Widely used for large K8s struct diffs | **Defer Until Trigger** | **Trigger**: Promote to direct (test-only) only if `PodSpec`/planner golden-diff tests become unreadable with `testify/assert.Equal`. |
| **`github.com/sourcegraph/conc` (`v0.3.0`, direct)** | Superseded by Go 1.25+ `sync.WaitGroup.Go` + `x/sync/errgroup` | **Trap / Avoid (Remove)** | **Footgun**: Used in only 1 file (`internal/datad/sandbox/protocol/ssh/server.go:139`) for a 5-line `panics.Catcher`. Replace with a 4-line `defer recover()` and drop from `go.mod`. |

---

## 3. Concrete Mapping: Where Each Library / Package Transforms `workspaces`

| Target Area / File Cluster | Library / Package Used | Exact Transformation |
| --- | --- | --- |
| All 5 reconcilers in `internal/controllers/workspaces/` | `pkg/k8s/reconcilex` (`Runner`, `Scope`, `Kube`, new `Scope.RequeueAfter`, `ClockOrReal`) + `controller-runtime` (`client.IgnoreNotFound`, `client.IgnoreAlreadyExists`) | Replace 29 manual `Status().Update`/`Patch` blocks, 30 hand-rolled `!IsNotFound` checks, 28 `SetControllerReference` blocks, 7 manual finalizer blocks, 5 `clock()` helpers, and `reconciledGeneration` context smuggling. |
| `pvc_binding.go`, `pvc_failure.go`, `pvc_resize.go` | `pkg/k8s/volumeclaim` + Go 1.26 `errors.AsType[T]` | Move `BindsOnFirstConsumer` & `FindProvisioningFailure(ctx, reader, pvc)` into `pkg/k8s/volumeclaim`; delete all `(&WorkspaceReconciler{Client: r.Client})` throwaway hacks. |
| `podReady`, `podUnschedulable`, `runtimePodTerminal`, 24 `meta.SetStatusCondition` sites | `pkg/k8s/conditions` (add `IsPodTerminal`) | Delete 1-line pass-through wrappers; standardize on `conditions.IsPodReady`, `conditions.PodUnschedulable`, `conditions.IsPodTerminal`, `conditions.Set`. |
| `internal/managerconfig/defaults.go` & `load.go` | Go 1.27 `cmp.Or` + explicit typed `merge*` helpers | Replace `dario.cat/mergo` (`mergeStruct`) with reflection-free typed merge + clone helpers; remove `dario.cat/mergo` from `go.mod`. |
| `storage_archive_pod.go`, `workspace_controller.go`, `workspace_docker.go` | Go 1.26 `new(expr)` + `k8s.io/utils/ptr.Deref` | Delete `boolPointer` helpers and replace `lo.ToPtr` / new `ptr.To` with `new(expr)`. |
| `internal/controllers/workspaces/runtime_definition.go` | `internal/managerconfig` (shared `path.Match` helper) + `slices.ContainsFunc` | Deduplicate namespace glob matching into `managerconfig` while preserving `path.Match` CRD semantics; replace `lo.ContainsBy` with `slices.ContainsFunc`. |
| `internal/storagearchive/` (extracted) | `aws-sdk-go-v2` (built-in adaptive retries) + `sync/atomic.Pointer` | Reactive hot-swappable `StorageArchiveClient` built from merged `managerconfig.Store`; do not layer `failsafe-go` on top of AWS SDK retries. |
| `internal/workspaceadmission/` & pure timer unit tests | `testing/synctest` (Go 1.25+ stdlib) | Replace `time.Sleep` / fake-clock boilerplate in pure-Go backoff and concurrency unit tests with deterministic `synctest.Test` bubbles. |
| `internal/datad/sandbox/protocol/ssh/server.go` (cleanup) | Go stdlib `defer recover()` | Remove single `panics.Catcher` usage and drop `github.com/sourcegraph/conc` from `go.mod`. |

---

## 4. Ordered Adoption Sequence & Handoff

1. **Batch A (Slice 0–1)**: Add `reconcilex.Scope.RequeueAfter` + `ClockOrReal`, move `BindsOnFirstConsumer`/`FindProvisioningFailure` to `pkg/k8s/volumeclaim` and `IsPodTerminal` to `pkg/k8s/conditions`, migrate `WorkspaceWarmPoolReconciler` to `reconcilex`, and replace `boolPointer` with `new(expr)` in touched files.
2. **Batch B (Slice 2)**: Replace `dario.cat/mergo` in `internal/managerconfig/defaults.go` with explicit typed `cmp.Or` merging (drop `mergo` from `go.mod`), introduce `ConfigSnapshot`/`ExecStore`/`HotMountPodStore`/`WarmPoolStore`/`RuntimePod`, and drop `sourcegraph/conc` in a tiny cleanup commit.
3. **Batch C (Slice 3–6)**: Extract `internal/storagearchive` and `internal/workspaceruntime`, adopt `testing/synctest` for new pure-Go backoff/state-machine tests, and finish migrating `WorkspaceExec`, `WorkspaceRetention`, `WorkspaceEnvironment`, and `Workspace` onto `reconcilex`.

**Next handoff**: Proceed to `imitate-code-taste` (for designing the exact Go signatures/facades of `ConfigSnapshot`, `RuntimePod`, `ExecStore`/`HotMountPodStore`/`WarmPoolStore`, and `features.Feature`) or execute **Slice 0** directly in an isolated worktree under `polish-repo`.

---

## 5. 2025–2026 Peer Go `go.mod` Radar (11-Repo Corpus)

Audited 11 active 2025–2026 Go repositories (`envoyproxy/gateway`, `coder/coder/v2`, `tailscale/tailscale`, `caddyserver/caddy/v2`, `kubernetes-sigs/agent-sandbox`, `ollama/ollama`, `charmbracelet/crush`, `modelcontextprotocol/go-sdk`, `pocketbase/pocketbase`, `cli/cli/v2`, `VictoriaMetrics`, `prometheus`).

**Macro trend**: Top Go projects are aggressively shrinking `go.mod` (`modelcontextprotocol/go-sdk`: ~7 direct deps; `kubernetes-sigs/agent-sandbox`: ~30 clean deps; `pocketbase`: dropped Echo for stdlib `net/http` + `log/slog`) while leaning on Go 1.25–1.27 stdlib. `rc` is already ahead of most peers on `go.yaml.in/yaml/v4`, `cel.dev/cel-go`, `connectrpc/v2`, `coder/websocket`, `otter/v2`, `failsafe-go`, `automemlimit`, and `otel v1.48`.

### Additional High-Signal Libraries Worth Adopting Across `rc`

| Library | Peer Proof (`go.mod`) | Target `rc` Integration Seam |
| --- | --- | --- |
| **`github.com/felixge/fgprof`** | `kubernetes-sigs/agent-sandbox`, `prometheus/prometheus` | Attach alongside `/debug/pprof/goroutineleak` in `cmd/rc-manager` and `cmd/rc-kube` for combined on-CPU + off-CPU wall-clock profiling of slow reconciles and blocked I/O. |
| **`github.com/charlievieth/fastwalk`** | `charmbracelet/crush` | Drop-in parallel `filepath.WalkDir` for `envbuild/pkg/fslayer` rootfs snapshot/diff hot paths. |
| **`charm.land/fang/v2`** (+ `lipgloss/v2` / `bubbletea/v2`) | `charmbracelet/crush` | Drop-in wrapper over `cmd/rcctl`'s existing `cobra` commands for styled help, error rendering, and manpages (can also modernize `briandowns/spinner` + `go-pretty`). |
| **`github.com/google/jsonschema-go`** | `modelcontextprotocol/go-sdk` | Clean, Google-maintained JSON Schema generation/validation for `envspec` or `rcctl` schemas (prefer over indirect `invopop/jsonschema`). |
| **`github.com/ncruces/go-sqlite3`** / **`modernc.org/sqlite`** | `charmbracelet/crush` / `pocketbase` | CGo-free embedded SQLite standards if `rc-kube` or `rcctl` ever needs local persistent state/history without breaking `CGO_ENABLED=0`. |

