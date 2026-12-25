# Follow-up slices after the reconcile and runtime redesign

This note lists the work that the
[reconcile and runtime redesign](2026-12-24-reconcile-and-runtime-redesign-spec.md)
and the [Pod Modules design](../workspaces/2026-12-25-pod-modules-design.md)
left open. Each item has its state, its evidence, and what unblocks it.

States:

- **In progress**: an approved slice that someone is building now.
- **Proposed**: a candidate slice. It needs owner approval before work starts
  (see "Scope Discipline" in `AGENTS.md`).
- **Bug** or **Debt**: a known defect or cleanup. Fix it as a bug fix or a
  narrow refactor.

When an item lands, delete its row here and record the result in the owning
design note or ADR.

## In progress

None.

## Proposed slices

### Feature Gates as rollout rules

- **Gap:** ADR 0016 has one Feature Gate, `docker.allowUnsafeDefaultRuntime`, a
  boolean in manager config. Devices have no gates.
- **Wanted:** user stories 41 to 44 ("Features and Feature Gates") in the
  [redesign spec](2026-12-24-reconcile-and-runtime-redesign-spec.md): gates use
  the same mechanism as manager config rollouts, a refused mode names the gate,
  and a gate change follows the applied definition.
- **Mechanism to reuse:** section 4, "Progressive Feature Gates & Cohort
  Rollouts", of
  [`manager-configmap-rollouts-and-hardening-spec.md`](../../../design/manager-configmap-rollouts-and-hardening-spec.md).
- **Unblocks when:** the owner approves the slice and decides whether Device
  Features get gates in the same slice.

### Runtime Definitions for Environments

- **Gap:** the Environment editor Pod is outside the ADR 0016 resolver. No
  Runtime Definition can apply to it, because the Environment spec has no
  RuntimeClass and the Environment controller never reads Runtime Definitions.
  A `TODO` in
  `internal/objects/workspaces/environmenteditor/environmenteditor.go` marks
  the gap.
- **Work if approved:** a RuntimeClass field on Environments, a watch on
  Runtime Definitions, and a pinned definition in Environment status, as
  Workspaces have.
- **Unblocks when:** the owner extends ADR 0016 to Environments.

### Pod Modules items the design deferred

Section 10, "Deferred", of the
[Pod Modules design](../workspaces/2026-12-25-pod-modules-design.md) lists
each with its trigger: live reload of the manifest, a `FeaturesReady`
Workspace condition, Module health streams, and replacing `bo` with
`errgroup`.

### Device follow-ups

From the Device Module "As built" note (section 9 of the Pod Modules design):

- **Diagnosis:** the Device controller only appends one Module line to the
  not-Ready message. Workspaces get a full Pod diagnosis.
- **KVM Probe:** the `device` Module has no Probe, so a node without KVM shows
  up only as a failed start.
- **Environment variables:** the manager still sets `RC_DEVICE_*` for images
  that run their own entrypoint. Remove them when no image does.
- **Platform:** the x86sim driver assumes iOS. A non-iOS driver needs a
  platform field on the DeviceDefinition or the driver config.
- **Installed marker:** `x86sim.HasInstalledRuntime` (used only when no runtime
  build is configured) could use the unpacked `RuntimeRoot/` directory as the
  marker once the installed layout is confirmed.

### Probes and Module reports

From the Feature renderers "As built" note (section 9 of the Pod Modules
design) and the cgroup fix:

- **GPU without Docker:** a GPU Pod without a Docker sidecar has no GPU Module,
  so its GPU is not in the Module table.
- **SPIFFE identity:** a missing SPIFFE socket or certificate fails only when
  the listeners start. A Probe would report it first.
- **Nesting result:** when the docker Module cannot nest the cgroup, it starts
  dockerd and logs a warning. The Runner can only attach a message to a Failed
  Module, so the Module table shows Running with no reason.

### Docker sidecar steps that the image entrypoint used to do

Both Docker modes now start `docker-init -- dockerd` and skip
`dockerd-entrypoint.sh`. The docker Module performs the cgroup nesting step.
Two other steps of the entrypoint are not ported yet:

- **Stale PID files:** the entrypoint removes stale `docker*.pid` files before
  dockerd starts. A dockerd that exits uncleanly and restarts in the same
  container could find a PID file whose PID is now reused.
- **Shared mount propagation:** the dind script runs `mount --make-rshared /`.
  Without it, `docker run -v ...:rshared` inside the Workspace does not
  propagate mounts.

Evidence: the WORKAROUND comment in
`internal/k8s/podspec/features/docker/docker.go` and `runDaemon` in
`internal/rckube/dockerd/`. Port each step into the docker Module when a user
needs it.

### Phase handler follow-ups

Every controller now builds its phases from handler structs (see
`pkg/k8s/reconcilex/README.md`). Left open:

- **Context metadata:** the Device controller (`lifecycleConnKey`) and the
  needy Actor controller (`daemonConnsFrom`) still pass data between phases
  through the context. The design keeps per-pass data in the pass state.
- **Exported handler types:** each controller package exports its
  `XxxPhase` and `NewXxxPhaseParams` types, so the packages' public API grew.
  Decide whether they stay exported.
- **Dependencies read once:** handlers read their dependencies when the table
  is built. A reconciler field changed after the first Reconcile is not seen,
  except `PodLogs` in the WorkspaceEnvironment controller, which is read per
  pass because a test replaces it.
- **Old names in comments:** some `ROOT CAUSE:` comments still name the phase
  functions that the handlers replaced.

### Hardening left after the review pass

The review of the redesign fixed the confirmed findings. These items came up
during that work and were left open:

- **Module socket accept errors:** `ServeModules` in
  `internal/rckube/supervisor/modules_endpoint.go` returns on any Accept
  error that is not a shutdown. Then `rc-kube modules` stops working for the
  rest of the run. Retry with the same backoff as the device servers.
- **Writes through `Kube()` in Observe:** the Pass write methods fail in an
  Observe or Blocked step, but a step that writes through `Kube()` directly is
  not checked. Wrap the client the step sees if that ever happens.
- **Old device metrics error collector:** `internal/metrics/device.go` keeps
  a `register(err)` closure like the one the Workspace controller replaced
  with `fo.NewMay0()`.
- **Silent cgroup nesting skip:** the docker Module skips nesting when
  `/sys/fs/cgroup` is not a cgroup2 mount rooted at `/`. It does not log the
  skip. On a Kata node the root is `/`, so nesting runs and
  `docker run --memory` works, but a future runtime with another root would
  lose memory limits without a log line.
- **Bounded process wait:** `runDaemon` in `internal/rckube/dockerd/` does not
  set `cmd.WaitDelay`. A grandchild that keeps a stdout or stderr pipe open
  can delay `Wait`. The process group kill covers this today.
- **gRPC handshake timeout:** the Device lifecycle and hardware servers set no
  `grpc.ConnectionTimeout`. A half-open connection delays the background
  `Stop` by up to 120 s.
- **One Module failure check:** WorkspaceWarmPool (`requiredModuleFailed` in
  `internal/controllers/workspaces/warmpool/replica_recycle.go`) checks every
  container. DeviceWarmPool (`deviceobj.DescribeModuleFailure`) checks only
  the Device container. One function in `internal/common/podmanifest` would
  remove the copy.
- **rc-kube image changes:** only a `RendererVersion` change replaces
  running Workspace and Device Pods. Decide whether a new rc-kube image
  should too.
- **Outdated reason for manager settings:** when a manager config setting
  changes the plan, the Outdated condition still says
  `RuntimeDefinitionAdvanced`, although no definition changed. Add a reason
  or a message that names the setting.
- **ADR 0016 and manager settings:** ADR 0016 says only definition and
  Feature Gate edits go through the update policy. Add a sentence about the
  manager settings that the Pod Manifest carries (decision R1 of the Pod
  Modules design).
- **DinD image and Docker storage:** the DinD image and the Docker storage
  class and size are only in the Pod plan fingerprint, so a change replaces
  an idle Pod under any policy. Decide whether they belong under the update
  policy.

### Faster wake

A wake on the staging cluster takes 44 to 59 s. Most of it is the new ephemeral Docker PVC: the iSCSI StorageClass takes 31 to 46 s to provision it, and the runtime Pod waits for the bind. The Pod then needs about 12 s to start. The manager's own work takes about one second.

- Create the next ephemeral Docker PVC when the Workspace suspends, so a wake finds a bound, empty volume.
- Or keep the Docker PVC across a suspend and have the Docker Module clear its data directory when the Pod starts.

Both keep one volume per suspended Workspace. Either one removes most of the wake time.

## Bugs

| Bug | Evidence | Fix direction |
| --- | --- | --- |
| The requested SPIFFE mode comes from the signer setting, not from the Workspace or the definition. | `internal/objects/workspaces/runtime_definition.go`: `PodCertificate` when a PodCertificate signer is configured, `CSI` otherwise. | Decide whether the request should list every mode the Workspace accepts, so the definition picks it. |
| Release builds carry no version. | `.goreleaser.yaml` builds `rcctl` without `-ldflags -X github.com/nekomeowww/rc/internal/version.Version=...`. The `Makefile` Windows targets build `rcctl.exe` and `rc-kube.exe` without it. The container images set it in their Dockerfiles. | Add the same `-X` flag to both. |
| A runtime Pod stuck before it starts (for example an init container in `ImagePullBackOff`) reports only "Workspace runtime Pod is starting" until a timeout. | `internal/controllers/workspaces/workspace/runtime_pod.go` (`startingMessage`); `RuntimePodDiagnosis` in `internal/objects/workspaces/runtime_plan.go` reads container waiting reasons but runs only for a terminal Pod. Same on `main`. | Append waiting reasons such as `ImagePullBackOff`, `ErrImagePull`, and `CreateContainerConfigError` to the starting message. |
| A PodCertificate Workspace on a node whose kubelet cannot project `ClusterTrustBundle` volumes never starts. | The Pod stays in `PodInitializing` with `FailedMount ... ClusterTrustBundle projection is not supported`. | The Workspace Plan cannot see node kubelet support. Consider a node label or Runtime Definition capability, or a clear Workspace condition for this mount error. |
| One Workspace wake on the staging cluster took 757 s instead of about 50 s. The new ephemeral Docker PVC bound after 45 s, but the manager created the runtime Pod 11 minutes later and sent no API requests in between. Every Workspace pass in that window took under 0.4 s. It happened once in 29 wakes and did not repeat in a 5-cycle repro. | API server audit log of the manager for the bench namespace, the CSI provisioner's `ProvisioningSucceeded` event, and the manager log. | Find what wakes a Workspace when its ephemeral Docker PVC binds after a wake recreated it. A test should delete and recreate the PVC within one pass, then bind it. |
| A WorkspaceWarmPool can leave an orphan Home or Docker PVC after a crash. The PVC names come from a new Pod name that is not recorded until the Pod exists. | `internal/controllers/workspaces/warmpool/replica_create.go` (`createReplica`). Same shape on `main`. | Record the replica name before the first create, or derive PVC names from a stable key so the next pass adopts or deletes them. |

## Debt

| Item | Evidence |
| --- | --- |
| `pkg/pki/zerotrust` imports the controller-runtime root package, which pulls the manager into a `pkg/` library. | `pkg/pki/zerotrust/provider.go` imports `sigs.k8s.io/controller-runtime`. |
| `WorkspaceManagedByLabel` is defined three times. | `apis/kubernetes/workspaces/v1alpha1/workspace_labels.go`, `internal/objects/workspaces/archive/config.go`, `internal/objects/workspaces/needy/names.go`. |
| `Pass.Apply` records no expectation on its patch path, so a pass that reads a lagging cache sends a stale patch and backs off on the conflict. | `REVIEW:` above `Apply` in `pkg/k8s/reconcilex/pass.go`. |
| The strconv alint rule is a model-based check and is noisy. A deterministic analyzer would be exact. | `.alint/design/go-strconv-over-fmt`. |
| Six test functions use underscore names. `AGENTS.md` asks for the case in `t.Run`. | `grep -rn 'func Test[A-Za-z0-9]*_' --include='*_test.go'` (metrics tests). |
| The golden runtime tests have no NVProxy or HAMi vGPU case. | `internal/objects/workspaces/testdata/runtime/`. |
| `SyncPVCSize` repeats the resize logic of `volumeclaim.EnsureSize`. | `internal/objects/workspaces/resize_sync.go`, `pkg/k8s/volumeclaim/resize.go`. |
| The Workspace aggregate parses the devices manifest with an anonymous struct, while `internal/objects/devices` already owns that shape. | `internal/objects/workspaces/workspace/workspace.go`. |
| The device and Workspace WarmPool helpers each have a private Pod volume to PVC name lookup. | `internal/objects/devices/warmpool.go`, `internal/objects/workspaces/warmpool.go`. |
| The reconcilex Hook wiring is proven by unit tests and a source scan of `cmd/rc-manager`, not on a running manager. Staging sets no `OTEL_*` exporter. | `cmd/rc-manager/main_test.go`, `internal/metrics/reconcile.go`. A Kind run with `OTEL_METRICS_EXPORTER=prometheus` would show `rc.reconcile.phase.*`. |
| The alint scan suggested `lo.Map` and `lo.Filter` in about ten loops. They were left as loops; each is short and some return early. | `.agents/polish-repo/2026-12-25/alint-scan-triage.md`. |
