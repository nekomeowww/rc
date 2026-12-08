# Package Architecture, Internal Design, and Security Hardening Refactor Plan

Status: **Proposed** (aligned via design review; implementation proceeds in phased, independent PRs).

## 1. Context & Problem Statement

`rc` ships three Go binaries from the root module (`manager`, `rc-kube`, `rcctl`) plus a separate, extractable Go module (`enva/`, wired via `go.work`). Over time, organic feature growth produced three structural issues verified by static import-graph analysis and `alint` scanning:

1. **Flat package fragmentation in `internal/`**: 27 top-level `internal/*` packages scatter tightly coupled domain concepts across unrelated directories (for example, Worktree logic spans 5 packages; Workspace/Execution/Lifecycle spans 6 packages; `rcctl`-only helpers sit at the root of `internal/`; and `internal/envcache` is completely unreferenced).
2. **Cross-binary dependency leak**: The `manager` binary transitively imports the entire in-pod daemon runtime (`internal/rckube` and `internal/osprocess`) solely because `internal/datad/gateway` borrows seven SSH constants and key helpers from `internal/datad/sandbox/protocol/ssh`.
3. **Entrypoint and `pkg/` boundary drift**:
   - `cmd/main.go` remains bare at `cmd/` root while `cmd/rc-kube` and `cmd/rcctl` live in per-binary subdirectories.
   - `pkg/metrics` defines `rc`-specific Workspace and Gateway OTel instruments used only by `manager`, breaking the `pkg/` reusability boundary.
4. **Deferred security & internal design debt**:
   - Default `rc-workspace` Role grants namespace-wide `secrets` CRUD and `credentials`/`agentcredentials` write access, and Environment editor Pods inherit the same ServiceAccount token mount.
   - `internal/datad/gateway/auth.go` silently falls back to plaintext gRPC when `--auth-grpc-ca-file` is empty.
   - `internal/rcplatform/build_pod.go` overwrites `run.SecurityContext` wholesale when running as UID 0, inadvertently dropping capability hardening, and does not yet wire an optional `RuntimeClassName`.

### Non-Goals

- **No multi-module split across the three `rc` binaries**: `manager`, `rc-kube`, and `rcctl` remain in the root `go.mod`; `enva/` remains a separate Go module via `go.work`.
- **No breaking renames of exported `pkg/` or `enva/` APIs** in this refactor cycle.
- **No breaking transport changes to `pkg/needy`** (the `needy` daemon currently serves h2c-only) and **no multi-Pod build split** in this cycle.

---

## 2. Target Layout

### 2.1 `cmd/` Entrypoints

All three binaries use thin per-binary `main.go` entrypoints under `cmd/<binary>/`, delegating CLI/flag/wiring logic to `internal/cli/<binary>/`:

```text
cmd/
  rc-manager/
    main.go
    needy_config_test.go
  rc-kube/
    main.go
  rcctl/
    main.go
```

**Migration impact of moving `cmd/main.go` → `cmd/rc-manager/main.go`**:
- Build references to update: `Makefile` (`build` and `run` targets) and `docker/images/controller/Dockerfile`.
- `make manifests` and `make generate` (`controller-gen`) are unaffected.
- `kubebuilder create api` / `kubebuilder create webhook` (`go.kubebuilder.io/v4`) hardcode `cmd/main.go`; future new APIs/webhooks will be registered manually in `cmd/rc-manager/main.go`.

### 2.2 `pkg/` Boundary

`pkg/` holds only self-contained, zero-`internal`-import libraries with a clear reusable protocol or primitive contract:

| Action | Package | Rationale |
| --- | --- | --- |
| **Add** | `pkg/sshproto` | Extracts the 7 shared SSH wire constants and key helpers (`DefaultPort`, `ProtocolALPN`, `ErrUnauthorized`, `LoadOrGenerateHostKey`, `GenerateEd25519Signer`, `ParseAuthorizedKeys`, `MatchAuthorizedKey`) from `internal/datad/sandbox/protocol/ssh`, symmetric with `pkg/envd` and `pkg/execd`. Severs `manager` from `rckube` and `osprocess`. |
| **Move out** | `pkg/metrics` → `internal/metrics` | Defines `rc`-specific Workspace lifecycle and Gateway OTel metrics, imported only by `manager`. |
| **Keep** | `pkg/{apierrors,echox,envd,execd,needy,output,pki,syncx,telemetry,tlsmux,utils}` | Reusable protocol, error, TLS, concurrency, telemetry, and CLI formatting packages. |

*(Optional follow-up: `internal/filecopy` has zero `rc` dependencies and may be promoted to `pkg/filecopy` if external reuse arises.)*

### 2.3 `internal/` Six-Domain Layout

`internal/` consolidates from 27 flat top-level packages into **6 cohesive subsystem roots** plus **5 lean cross-cutting packages**:

```text
internal/
  cli/                          # Binary-specific CLI commands, flags, and bootstrap wiring
    manager/
    rckube/
    rcctl/
      audit/                    # Moved from internal/audit (rcctl-only)
      cluster/
      command/
      commands/
      credentials/              # Moved from internal/credentials (rcctl-only)
      kubeconfig/               # Moved from internal/kubeconfig (rcctl-only)
      progress/
  controller/                   # Kubernetes reconcilers (kubebuilder layout preserved)
    repositories/
    workspaces/
  repositories/                 # Repository & Worktree domain (manager + rcctl)
    access/                     # Moved from internal/repositoryaccess
    worktreebootstrap/          # Moved from internal/worktreebootstrap
    worktreeownership/          # Moved from internal/worktreeownership
    worktreestorage/            # Moved from internal/worktreestorage
  workspaces/                   # Workspace, Execution, and Lifecycle domain
    admission/                  # Moved from internal/workspaceadmission
    execution/                  # Moved from internal/execution
    executionretention/         # Moved from internal/executionretention
    lifecycle/                  # Moved from internal/lifecycle
    runtimepolicy/              # Moved from internal/runtimepolicy
  runtime/                      # Pod spec builders & in-pod daemon runtime
    platform/                   # Moved from internal/rcplatform
    native/                     # Moved from internal/rcnative
    rckube/                     # Moved from internal/rckube (+ activation/)
    osprocess/                  # Moved from internal/osprocess
  dataplane/                    # Renamed from internal/datad
    gateway/                    # manager-only external gateway (+ echo/)
    sandbox/protocol/           # rc-kube-only sandbox protocol servers (envd, execd, ssh)
  conditions/                   # Cross-domain K8s Condition helpers
  filecopy/                     # Cross-binary tar-stream copy (rcctl + rc-kube)
  holdset/                      # Cross-domain lease/holder tracking
  metrics/                      # Moved from pkg/metrics (manager-only OTel metrics)
  version/                      # Build version metadata
  volumeclaim/                  # Cross-domain PVC helpers
```

**Deleted**:
- `internal/envcache` — zero production or external test importers anywhere in `./...`.

### 2.4 Complete Migration Table (Old → New)

| Current Path | Target Path | Binary Consumers |
| --- | --- | --- |
| `cmd/main.go`, `cmd/needy_config_test.go` | `cmd/rc-manager/` | `manager` |
| `pkg/metrics` | `internal/metrics` | `manager` |
| *(extracted from `internal/datad/sandbox/protocol/ssh`)* | `pkg/sshproto` | `manager`, `rc-kube` |
| `internal/envcache` | *(delete)* | none |
| `internal/audit` | `internal/cli/rcctl/audit` | `rcctl` |
| `internal/credentials` | `internal/cli/rcctl/credentials` | `rcctl` |
| `internal/kubeconfig` | `internal/cli/rcctl/kubeconfig` | `rcctl` |
| `internal/repositoryaccess` | `internal/repositories/access` | `manager`, `rcctl` |
| `internal/worktreebootstrap` | `internal/repositories/worktreebootstrap` | `manager`, `rcctl` |
| `internal/worktreeownership` | `internal/repositories/worktreeownership` | `manager`, `rcctl` |
| `internal/worktreestorage` | `internal/repositories/worktreestorage` | `manager`, `rcctl` |
| `internal/workspaceadmission` | `internal/workspaces/admission` | `manager`, `rcctl` |
| `internal/execution` | `internal/workspaces/execution` | all 3 |
| `internal/executionretention` | `internal/workspaces/executionretention` | `manager` |
| `internal/lifecycle` | `internal/workspaces/lifecycle` | all 3 |
| `internal/runtimepolicy` | `internal/workspaces/runtimepolicy` | `manager`, `rcctl` |
| `internal/rcplatform` | `internal/runtime/platform` | `manager`, `rcctl` |
| `internal/rcnative` | `internal/runtime/native` | all 3 |
| `internal/rckube` | `internal/runtime/rckube` | `rc-kube` only |
| `internal/osprocess` | `internal/runtime/osprocess` | `rc-kube` only |
| `internal/datad` | `internal/dataplane` | `manager` (`gateway`), `rc-kube` (`sandbox`) |
| `internal/{cli,controller,conditions,filecopy,holdset,repositories,version,volumeclaim,workspaces}` | *(stay in place)* | unchanged |

---

## 3. Dependency Direction Invariants

```mermaid
flowchart TD
    CMD_MGR["cmd/rc-manager"] --> CLI_MGR["internal/cli/manager"]
    CMD_MGR --> CTRL["internal/controller/*"]
    CMD_MGR --> GW["internal/dataplane/gateway"]
    CMD_MGR --> METRICS["internal/metrics"]

    CMD_KUBE["cmd/rc-kube"] --> CLI_KUBE["internal/cli/rckube"]
    CLI_KUBE --> RCKUBE["internal/runtime/rckube"]
    CLI_KUBE --> SBX["internal/dataplane/sandbox/protocol/*"]
    SBX --> RCKUBE
    RCKUBE --> OSPROC["internal/runtime/osprocess"]

    CMD_CTL["cmd/rcctl"] --> CLI_CTL["internal/cli/rcctl/*"]

    CTRL --> REPOS["internal/repositories/*"]
    CTRL --> WS["internal/workspaces/*"]
    CTRL --> PLAT["internal/runtime/platform"]

    CLI_CTL --> REPOS
    CLI_CTL --> WS
    CLI_CTL --> PLAT

    GW --> SSHPROTO["pkg/sshproto"]
    SBX --> SSHPROTO
    GW --> PKG["pkg/* (envd, execd, apierrors, echox, tlsmux, pki)"]
    SBX --> PKG
```

**Hard rules (verifiable with `go list` in CI/tests)**:
1. `cmd/rc-manager` must **never** transitively import `internal/runtime/rckube`, `internal/runtime/osprocess`, or `internal/dataplane/sandbox/...`.
2. `cmd/rc-kube` must **never** transitively import `internal/controller/...`, `internal/dataplane/gateway/...`, or `internal/cli/rcctl/...`.
3. `pkg/...` must **never** import `internal/...`.
4. `enva/...` must **never** import `github.com/nekomeowww/rc/...`.

---

## 4. Security Hardening (Deployment-Compatible Scope)

Included as dedicated phases so behavior changes stay cleanly separated from pure package moves.

### 4.1 `rc-workspace` Default Role RBAC & Editor Pod Isolation

- **Environment editor Pods** (`internal/controller/workspaces/environment_runtime.go`): set `AutomountServiceAccountToken: false` unconditionally (editor Pods perform local filesystem editing and do not call the Kubernetes API).
- **Default `rc-workspace` Role** (`internal/controller/workspaces/workspace_controller.go`):
  - `secrets`: narrow from `get;list;watch;create;update;patch;delete` to **`create` only** — preserves nested `rcctl run` / `exec` creating transient per-execution env Secrets while blocking lateral reads of other Workspaces', controller, or registry Secrets in the namespace.
  - `configs.rc.ayaka.io` (`credentials`, `agentcredentials`): narrow from full CRUD to **read-only (`get;list`)** — preserves `rcctl` credential preflight/auto-selection while preventing untrusted workspace code from rewriting namespace credentials. (`rcctl cred import` is expected to run outside a Workspace or under an explicit operator/orchestrator Role.)

### 4.2 Gateway External Auth gRPC Transport

- **`internal/dataplane/gateway/auth.go` & `options.go`**:
  - Replace positional timeout + implicit `caFile == ""` insecure fallback with functional options (`WithTimeout`, `WithCAFile`, `WithSPIFFE`, `WithInsecure`).
  - Fail closed when neither SPIFFE, CA file, nor explicit `--auth-grpc-insecure` is provided.
  - Keep existing deployments migrating smoothly by documenting `--auth-grpc-insecure` explicitly for local/mesh-protected setups.

### 4.3 Build Pod Container Hardening & Optional RuntimeClass

- **`internal/runtime/platform/build_pod.go` (`run` init container)**:
  - Stop replacing `run.SecurityContext` wholesale (which silently dropped `Capabilities.Drop: ["ALL"]` and `AllowPrivilegeEscalation`). Preserve `Capabilities.Drop: ["ALL"]` and add only the minimal capability set required by package managers (`CHOWN`, `DAC_OVERRIDE`, `FOWNER`, `SETUID`, `SETGID`).
  - Wire optional `RuntimeClassName` (for example Kata or gVisor) through manager config → `BuildPodIntent` → build Pod spec (resolving the existing `TODO` in `build_pod.go`).
- **Deferred (out of scope for this cycle)**:
  - `pkg/needy` TLS enforcement (blocked on `needy` daemon supporting TLS beyond h2c).
  - Splitting `prepare` / `run` / `publish` into separate Pods.

---

## 5. High-ROI Internal Design Cleanup & `alint` Calibration

### High-ROI Internal Refactors (Zero Exported API Breakage)

1. **`internal/dataplane/gateway/auth.go`**: Covered by §4.2 (eliminates positional optional timeout + magic empty-string sentinel).
2. **`internal/dataplane/sandbox/protocol/envd/connectrpc/filesystem_rpc.go`**: Replace brittle substring check (`"is not a directory"`) with `errors.Is(err, syscall.ENOTDIR)`.
3. **`pkg/tlsmux/tlsmux.go`**: Avoid mutating receiver configuration inside `ServeListener` and deduplicate `dispatch`.
4. **Eliminate mutable global slices**: Replace exported mutable slices in `internal/controller/workspaces/gpu.go` (`DefaultGPUResourceNames`) and `internal/runtime/rckube/session_ignore.go` (`DefaultSessionIgnorePatterns`) with functions returning fresh copies.
5. **Readable flow & responsibility cleanup**:
   - `internal/runtime/platform/pods.go`: Split Linux vs. Windows Pod construction cleanly instead of building Linux defaults and undoing them for Windows.
   - `internal/controller/workspaces/environment_build.go`: Encapsulate build-Pod annotations, `enva` → CRD status/activation mapping, and termination-log parsing into cohesive types/methods.

### `alint` False-Positive / Calibration Notes

Do **not** rename idiomatic Go shorthands that carry negative ergonomic value:
- `pkg/apierrors` (`BadRequest`, `NotFound`, etc.) and `pkg/echox` (`JSON`, `OK`, `NoContent`, `Bytes`).
- `pkg/utils/humantime` (`Duration.Std`), `pkg/telemetry` (`TraceparentFromContext`).
- `enva/pkg/fslayer` (`Empty`), `enva/pkg/fspath` (`Abs.Rel`), and `enva/pkg/builder/builder.go` (`PrepareResult.Error` / `RunResult.Error`, intentionally serialized across the multi-container `prepare → run → publish` handoff).

---

## 6. Phased PR Execution Roadmap

Each phase is designed as an independent, green-CI PR with clear review boundaries:

| Phase | PR Title / Scope | Nature | Key Verification |
| --- | --- | --- | --- |
| **Phase 0** | **Sever `manager → rckube` leak, drop dead `internal/envcache`, move `pkg/metrics` → `internal/metrics`**<br>• Extract `pkg/sshproto`<br>• Delete `internal/envcache`<br>• Move `pkg/metrics` → `internal/metrics` | Pure refactor | `go test -race ./...`, `make lint`, verify `go list -f '{{range .Deps}}{{println .}}{{end}}' ./cmd` contains neither `rckube` nor `osprocess` |
| **Phase 1** | **Move `cmd/main.go` → `cmd/rc-manager/main.go`**<br>• Move `cmd/main.go` & `cmd/needy_config_test.go`<br>• Update `Makefile`, `docker/images/controller/Dockerfile`, `AGENTS.md` | Pure refactor | `make build`, `go test ./cmd/...`, `make lint` |
| **Phase 2** | **Consolidate `internal/` into 6 domain roots**<br>• `audit`/`credentials`/`kubeconfig` → `internal/cli/rcctl/`<br>• `repositoryaccess`/`worktree*` → `internal/repositories/`<br>• `workspaceadmission`/`execution*`/`lifecycle`/`runtimepolicy` → `internal/workspaces/`<br>• `rcplatform`/`rcnative`/`rckube`/`osprocess` → `internal/runtime/`<br>• `internal/datad` → `internal/dataplane/` | Pure refactor (may split into 2 PRs if diff is large: CLI+Repos+Workspaces, then Runtime+Dataplane) | `make test lint`, `go list` import-boundary check |
| **Phase 3** | **Security hardening (RBAC, Gateway auth TLS, Build Pod)**<br>• Editor Pod `automountServiceAccountToken: false`<br>• Default `rc-workspace` Role verb tightening<br>• `gateway/auth.go` options + fail-closed + `--auth-grpc-insecure`<br>• `build_pod.go` capability hardening + optional `RuntimeClassName` | Behavior change (security) | Unit + envtest controller tests, `make lint` |
| **Phase 4** | **High-ROI internal design cleanup**<br>• `tlsmux.go`, `filesystem_rpc.go`, mutable global slices<br>• `internal/runtime/platform/pods.go` readable flow<br>• `internal/controller/workspaces/environment_build.go` responsibility boundaries | Internal refactor | `make test lint` |
| **Phase 5** | **Docs & `AGENTS.md` sync**<br>• Update `AGENTS.md` package map & dependency invariants<br>• Add `go list` import-boundary test so `manager → rckube` cannot regress | Docs + guardrail test | `make test lint` |
