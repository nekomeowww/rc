---
status: accepted
date: 2026-12-25
---

# Pod Manifest and rc-kube Modules

This note designs how the manager tells `rc-kube` which Features a Pod runs,
and how `rc-kube` checks, starts, and reports each in-Pod part. It builds on
[ADR 0016](../../../adr/0016-resolve-one-runtime-definition-per-workload.md)
and the terms in [Terms and Concepts](../../../TERMS_AND_CONCEPTS.md).
Prior art and pinned sources are in the
[research note](2026-12-25-pod-modules-research-note.md), which this design
cites as "research" (sections 1 to 7). Package paths use the target layout of
the process-zone restructure (`internal/common`, `internal/rckube`,
`internal/datad`, `internal/k8s`).

Items marked **Question** were owner decisions. Their answers are collected in
[Open questions](#12-open-questions).

## 1. Problem

The manager decides each Feature and its mode once, in
`runtimedefinition.decideFeatures`
(`internal/objects/configs/runtimedefinition/features.go`). The result is
`Plan.Features`, a sorted list of `EnabledFeature{Name, Mode}`, and it is
published in `status.runtime.features`.

Inside the Pod, `rc-kube` has no notion of a Feature. Its parts turn on in
three unrelated ways:

- **By subcommand.** `serve`, `serve-device`, and `docker-lazy` each run a
  different set of parts.
- **By flag presence.** The Data Plane runs when any of `--execd-listen`,
  `--data-plane-listen`, or `--ssh-listen` is set
  (`cmd/rc-kube/serve_dataplane.go`, `dataPlaneOptions.enabled`).
- **By probing.** `docker-lazy` calls `nvidia.EnsureSpec("/", ...)` before it
  starts dockerd. The call writes a GPU CDI spec only when
  `/dev/nvidia[0-9]*` exists. An error is printed to stderr and ignored
  (`cmd/rc-kube/docker_lazy.go`, `ensureStarted`). A Pod whose plan says
  "GPU, mode HostDevice" but that has no device nodes runs without a GPU and
  reports nothing.

The manager side also renders some Features from the wrong input:

- `PlanGPU` (`internal/objects/workspaces/gpu.go`) chooses DRA claims or
  extended resources from manager config `gpu.mode`. It never reads the GPU
  mode in the plan.
- `dataPlaneSPIFFEWiring` (`internal/runtime/platform/pods.go`) chooses a
  PodCertificate projection or the SPIFFE CSI volume from
  `PodCertificateSigner`, a manager config value. It never reads the Data
  Plane mode in the plan.

The resolver can pick a mode that is not the first one requested. For GPU in
DRA mode, `GPUModes` requests `HostDevice` or `NVProxy`, and the resolver
takes whichever the runtime provides. Without DRA, the request has no modes,
and the resolver takes the first mode the runtime provides. In both cases the
renderer does not look at the result. So a mode the resolver chose is not
necessarily the mode the Pod renders. Today the SPIFFE request has one mode
built from the same config value, so the two agree by accident. This is a
latent bug. Slice M1 fixes it test-first.

Finally, nothing reports which in-Pod parts run, which cannot run here, and
which failed. ADR 0016 rejects this: "a Workspace that silently runs with
less than it asked for fails later, inside the Workspace, where the cause is
hard to see".

## 2. Pod Manifest

A **Pod Manifest** is one typed, versioned document that says which Modules
run in each container of a Pod and how they are configured. The manager
renders it. `rc-kube` reads it. It lives in `internal/common/podmanifest`, so
both sides share one Go type and one encoder.

Rules:

- **One source.** The manager renders the manifest only from `Plan.Features`
  and the values that already decide the Pod (see the WarmPool rule below).
  A renderer never reads manager config for a Feature's mode.
- **Typed, no reflection.** Each Module has its own config struct, held by a
  pointer field. A nil pointer means "not in the manifest". There is no
  `json.RawMessage` and no `map[string]any`.
- **One channel.** It is delivered as one base64url JSON argument,
  `--manifest`, the same way `--services` is delivered today. This costs zero
  Kubernetes API calls and is fixed for the container's life. The argument is
  far below the 128 KiB per-string limit (`MAX_ARG_STRLEN`, research 7).
- **Never mixed with old flags.** When `--manifest` is set, any flag that a
  manifest Module owns is an error. There is no silent precedence (the
  kata-agent pitfall, research 5).
- **No secrets.** The argument is visible in the Pod object and in
  `/proc/<pid>/cmdline`. Token values, keys, and credentials stay in files
  and Secrets; the manifest holds only their paths.
- **WarmPool Pods stay claimable.** The manifest holds only values that the
  WarmPool claim match already covers: the Plan fingerprint, plus the
  WarmPool topology hash. A test asserts that two Workspaces that can claim
  the same WarmPool Pod render byte-identical manifests. Per-Workspace
  identity stays where it is today.

```go
// Package podmanifest is the wire contract between the manager and rc-kube
// for which Modules run in each container of a Pod.
package podmanifest

// APIVersion is the only version rc-kube accepts. A different value fails
// decoding; there is no conversion.
const APIVersion = "podmanifest.rc/v1alpha1"

// Manifest lists the Modules of one Pod. A nil field means the Module is not
// in the manifest.
type Manifest struct {
	APIVersion string `json:"apiVersion"`
	// Fingerprint is the Workspace Plan fingerprint the manifest was
	// rendered from.
	Fingerprint string `json:"fingerprint"`

	DataPlane *DataPlane `json:"dataPlane,omitempty"`
	Docker    *Docker    `json:"docker,omitempty"`
	GPU       *GPU       `json:"gpu,omitempty"`
	Device    *Device    `json:"device,omitempty"`
}

// Docker configures the Docker Module in the Docker sidecar.
type Docker struct {
	Mode        runtimedef.DockerMode `json:"mode"`
	Lazy        bool                  `json:"lazy,omitempty"`
	BlockDevice string                `json:"blockDevice,omitempty"`
}

// GPU configures the GPU CDI Module.
type GPU struct {
	Mode runtimedef.GPUMode `json:"mode"`
}

// Encode returns the base64url JSON form used by the --manifest argument.
func Encode(m *Manifest) (string, error)

// Decode parses the --manifest argument and checks APIVersion.
func Decode(arg string) (*Manifest, error)
```

Example, decoded (placeholder values):

```json
{
  "apiVersion": "podmanifest.rc/v1alpha1",
  "fingerprint": "3f2a9c...",
  "dataPlane": {
    "mode": "PodCertificate",
    "execdListen": ":44772",
    "envdListen": ":49983",
    "credentialDir": "/run/rc/spiffe"
  },
  "docker": {
    "mode": "Unprivileged",
    "lazy": true,
    "blockDevice": "/dev/rc-docker-data"
  },
  "gpu": {
    "mode": "HostDevice"
  }
}
```

**Question (R1), decided in section 12.** The approved wording says "rendered only from
`Plan.Features`". Listen ports, the gateway SPIFFE ID, and the Docker image
are not Features. This draft reads the rule as: modes come only from
`Plan.Features`; other settings come from the same Pod intent the renderer
already uses, and must be covered by the WarmPool match. Confirm, or move
those settings into the plan.

## 3. Module contract

A **Module** is one in-Pod part that `rc-kube` can check, start, and report,
such as the Docker daemon proxy or the SSH Data Plane listener. A Module is
not a Feature: a Feature is what a workload turns on, and one Feature can
need several Modules (Data Plane identity plus three listeners). Some Modules
belong to no Feature; they are the **core** of a container, such as the
Supervisor.

The contract lives in `internal/rckube/module`. It copies the shape of
node-feature-discovery sources and containerd plugins (research 1 and 4): a
tiny required interface, and optional interfaces found by type assertion.

```go
package module

// Name identifies a Module, for example "docker" or "gpu-cdi".
type Name string

// Module is one in-Pod part that the host can check, start, and report.
type Module interface {
	Name() Name
}

// Prober checks the host facts that the RuntimeDefinition claims for this
// Module. It must not change the host. A *CapabilityMissingError says which
// claim failed.
type Prober interface {
	Probe(ctx context.Context, host Host) (Facts, error)
}

// Starter acquires what the Module needs. Start must not block.
type Starter interface {
	Start(ctx context.Context) error
}

// Server runs the Module's long-running loop until ctx ends. A return
// before ctx ends moves the Module to Failed with reason Exited.
type Server interface {
	Serve(ctx context.Context) error
}

// Readier returns when a started Module serves.
type Readier interface {
	Ready(ctx context.Context) error
}

// Stopper releases what Start acquired.
type Stopper interface {
	Stop(ctx context.Context) error
}
```

A one-shot Module (the GPU CDI spec writer) implements `Prober` and `Starter`.
A daemon (lazy dockerd, a Data Plane listener) adds `Server`, `Readier`, and
`Stopper`.

### Constructors

Constructors use the Fx shape without importing fx: the outer function takes
variants, the params struct carries dependencies, and fields stay private.

```go
type NewDockerModuleParams struct {
	Config *podmanifest.Docker
	Runner osprocess.Runner
}

func NewDockerModule() func(params NewDockerModuleParams) (*DockerModule, error) {
	return func(params NewDockerModuleParams) (*DockerModule, error) {
		return &DockerModule{config: params.Config, runner: params.Runner}, nil
	}
}
```

**Question (R2), decided in section 12.** Inside a package named after one Module (for example
`internal/rckube/dockerlazy`), the naming rules prefer `dockerlazy.NewModule`
and `NewModuleParams` over `dockerlazy.NewDockerModule`. Keep `NewXxxModule`
only where one package builds several Modules (`internal/datad/dataplane`).

### Registration

`Requires` is data in the registration table, not a method. The table also
names the container and whether a core Module is required. The wiring in
`cmd/rc-kube` fills each params struct by hand, so no reflection is needed.

```go
// Registration describes one Module to the host.
type Registration struct {
	Name      Name
	Container string // "rc-kube", "docker", or "device"
	Requires  []Name
	// Core Modules run without a manifest entry. Required applies only to
	// them; a manifest entry is always required.
	Core     bool
	Required bool
	// Enabled reports whether the manifest turns the Module on.
	Enabled func(m *podmanifest.Manifest) bool
	New     func(env Env) (Module, error)
}

// NewHost validates the table and returns a host for one container. It
// fails on an unknown or duplicate name, a cycle, or a Requires edge that
// crosses containers.
func NewHost(container string, table []Registration, opts ...Option) (*Host, error)
```

```go
var registrations = []module.Registration{
	{
		Name:      gpucdi.ModuleName,
		Container: podspec.DockerContainerName,
		Enabled:   func(m *podmanifest.Manifest) bool { return m.GPU != nil && m.Docker != nil },
		New: func(env module.Env) (module.Module, error) {
			return gpucdi.NewModule()(gpucdi.NewModuleParams{Config: env.Manifest.GPU})
		},
	},
	{
		Name:      dockerlazy.ModuleName,
		Container: podspec.DockerContainerName,
		Requires:  []module.Name{gpucdi.ModuleName},
		Enabled:   func(m *podmanifest.Manifest) bool { return m.Docker != nil },
		New:       newDockerModule,
	},
}
```

A `Requires` edge to a Module that is not enabled is ignored, so Docker
without GPU still starts. An edge to an enabled Module that is not Running
blocks the dependent.

### Ordering

The host starts Modules in dependency order. A dependent starts only after
each dependency is Ready, not only started (s6-rc, research 3). On shutdown,
or on a required failure, the host stops started Modules in reverse order.
Each Module has a start timeout; a hang becomes `Failed` with reason
`StartTimeout`.

The host does not use `bo` for ordering. `bo` v1.1.1 runs every start hook in
its own goroutine and every stop hook in its own goroutine, so it keeps
neither start order nor reverse stop order, and `Start` returns no error
(research 6). The host may hand its `Serve` loops to `bo`, or to `errgroup`
with `signal.NotifyContext`, as the outer signal shell.

## 4. Probes

A **Probe** is a read-only check that a Module runs before it starts. It
verifies that the host really provides what the RuntimeDefinition claims
for the decided mode. It returns **Facts** (what it observed) and, when a
claim does not hold, a `*CapabilityMissingError` that names the claim by its
`runtimedef` capability path.

```go
// Host is the injected boundary for probes. Tests point Root at a temporary
// directory and replace Kernel.
type Host struct {
	Root    string   // "/" in a Pod
	Environ []string // os.Environ() in a Pod
	Kernel  Kernel
}

// Kernel holds the checks a fake root directory cannot answer.
type Kernel interface {
	KVMAPIVersion(path string) (int, error)
	CanCreateUserNamespace(ctx context.Context) (bool, error)
}

// Facts are observations, in the node-feature-discovery shape.
type Facts struct {
	Flags      []string            `json:"flags,omitempty"`
	Attributes map[string]string   `json:"attributes,omitempty"`
	Instances  []map[string]string `json:"instances,omitempty"`
}

// CapabilityMissingError says which RuntimeDefinition claim the host does
// not provide.
type CapabilityMissingError struct {
	Path string // for example "capabilities.resources.gpu.hostDevice"
	Fact string // for example "no /dev/nvidia[0-9]* device node"
}
```

Probes are pure Go reads of `/dev`, `/proc`, and `/sys`. They never run
helper binaries such as `nvidia-smi` (the NFD hooks lesson, research 4).
`nvidia.Discover(rootDir, environ)` already has this shape.

| Feature, mode | Capability path | Probe | Source |
| --- | --- | --- | --- |
| `gpu`, `HostDevice` / `NVProxy` | `capabilities.resources.gpu.hostDevice` / `.nvproxy` | `/dev/nvidia[0-9]*`, `nvidiactl`, `nvidia-uvm` are character devices; reuse `pkg/cdi/dind/nvidia` | existing package |
| `gpu`, `VFIO` | `capabilities.resources.gpu.vfio` | `/dev/vfio/vfio` and group nodes are character devices | Linux v6.12 `Documentation/driver-api/vfio.rst` (research table) |
| `docker`, `Unprivileged` | `capabilities.docker.unprivileged` | user namespace creatable; cgroup v2 with writable delegated controllers; `/dev/fuse` when the storage driver needs it | user_namespaces(7); Linux v6.12 `cgroup-v2.rst` |
| `docker`, `Privileged` / `UnsafePrivileged` | `capabilities.docker.privileged` / `.unsafePrivileged` | `CapEff` has `CAP_SYS_ADMIN`; cgroup writable | proc_pid_status(5); `unix.CAP_SYS_ADMIN` |
| `docker` with Block storage | `capabilities.storage.volume.modes` | each manifest device path is a block device | Linux v6.12 `sysfs-block` ABI |
| `dataPlane`, `CSI` / `PodCertificate` | `capabilities.trust.spiffe.modes` | Workload API socket, or credential files, present | `pkg/pki/zerotrust/providerspiffe` |
| core (KVM users) | none today | open `/dev/kvm`, `KVM_GET_API_VERSION` returns 12 | Linux v6.12 `include/uapi/linux/kvm.h` (hand-coded with provenance; not in `x/sys`) |
| core (LXCFS) | `capabilities.storage.lxcfs` | `/proc/self/mountinfo` has `fuse.lxcfs` over `/proc/meminfo` and friends | lxcfs v7.0.0 README |

The research note holds the pinned permalinks and line anchors for each
source. Constants from `golang.org/x/sys/unix` are used where they exist.

A failing Probe for a decided mode makes the Module `Unavailable` with reason
`CapabilityMissing`. The message carries the capability path and the fact,
for example
`capabilities.resources.gpu.hostDevice: no /dev/nvidia[0-9]* device node`.

On Windows (Hyper-V Workspaces), Linux probes report `Unavailable` with
reason `UnsupportedOS`. They are not skipped silently. Build tags keep Linux
syscalls out of Windows builds.

## 5. Required, optional, and states

**Required** means "this container must not run without it". Every Module
the manifest turns on is required, because the manager enabled the Feature
it serves (ADR 0016: never run with less than asked). A core Module's
registration says whether it is required. Required is a property of the
deployment, not of the Module (containerd `required_plugins`, research 1).

### States

| State | Meaning | Reasons (closed set) |
| --- | --- | --- |
| `Disabled` | Not in the manifest. Its Probe does not run. | `NotInManifest` |
| `Unavailable` | Cannot run here. Terminal for this container run. | `CapabilityMissing`, `DependencyUnavailable`, `UnsupportedOS` |
| `Starting` | Probe passed; `Start` or `Ready` is running. | none |
| `Running` | `Ready` returned. | none |
| `Failed` | Was meant to run and broke. | `StartFailed`, `StartTimeout`, `Exited` |

Transitions: `Starting` goes to `Running` or `Failed`. `Running` goes to
`Failed` when `Serve` returns early. Shutdown is not a Module outcome, so
there is no `Stopped` state. Every Module stays in the listing, including
`Disabled` and `Unavailable` ones (the systemd pitfall, research 2).

A Module whose required dependency is `Unavailable` or `Failed` becomes
`Unavailable` with reason `DependencyUnavailable` and a message that names
the dependency. Independent Modules continue (s6-rc, research 3).

### Failure handling

- **Optional Module fails:** record the state and reason, keep running.
- **Required Module fails:** stop started Modules in reverse order, write the
  Module table to the termination message file, and exit non-zero. The
  kubelet restarts the container, and CrashLoopBackOff makes the failure
  visible. `rc-kube` adds no retry loop of its own (the runit pitfall,
  research 3).

### Reporting with zero API calls

- **Termination message.** `rc-kube` writes a compact JSON Module table to
  `terminationMessagePath`. The kubelet copies at most 4 KiB per container
  and 12 KiB per Pod (research 7), so the table keeps one short row per
  Module and trims messages first. It rewrites the file atomically on every
  state change, so an OOM kill or panic still leaves the last known table.
  The runtime container keeps policy `FallbackToLogsOnError`; the file wins
  when it is not empty.

  ```json
  {"v":1,"fp":"3f2a9c...","modules":[["docker","Unavailable","CapabilityMissing","capabilities.docker.unprivileged: cannot create user namespace"],["gpu-cdi","Running"]]}
  ```

- **Manager side.** The manager already watches Workspace Pods and copies
  `state.terminated.message` and `lastState.terminated.message` into a
  condition (`RuntimePodDiagnosis` in
  `internal/objects/workspaces/runtime_plan.go`). It decodes the table when
  the exit code is non-zero, and ignores it otherwise.
- **Readiness.** `/healthz` on the existing health listener fails until
  every required Module is `Running`. The kubelet then keeps the Pod
  not-Ready, so a WarmPool Pod with a missing capability is never claimed.
- **Listing.** `rc-kube modules` prints the table, like `lsmod` or
  `ctr plugins ls`. It reads the Supervisor's local socket. The health
  listener also serves `GET /modules` with the same JSON.
- **Dry run.** `rc-kube modules --probe` runs every Probe and prints Facts
  without starting anything (`systemd-analyze condition`, research 2).

```text
NAME          CONTAINER  REQUIRED  STATE        REASON             SINCE
supervisor    rc-kube    yes       Running                         41s
execd         rc-kube    yes       Running                         40s
gpu-cdi       docker     yes       Running                         39s
docker        docker     yes       Running                         38s
lxcfs         rc-kube    no        Unavailable  CapabilityMissing  41s
```

Output uses `pkg/output` (table, JSON, YAML).

**Question (R3), decided in section 12.** The health listener is a TCP port on the Pod IP. `/modules`
there is readable by anything that reaches the Pod. Facts hold no secrets,
but they describe the node. Keep `/modules` on the local socket only, or
serve it through the gateway, if this exposure is not wanted.

## 6. One entrypoint

`rc-kube run` replaces `serve`, `serve-device`, and `docker-lazy` as the
container entrypoint. Every container that runs `rc-kube` gets the same
`--manifest` and its own `--container=<name>`. The host builds the Module
graph for that container only and runs its entries. The old subcommands stay
until slice M5 deletes them.

The same manifest goes to every container so each one sees the whole Pod's
decisions. It is small, so the cost is low.

**Question (R4), decided in section 12.** In non-lazy Docker mode the `docker` sidecar runs dockerd
directly, without `rc-kube` (`internal/runtime/platform/docker.go`). It then
has no Module host and no report. Options: always run the sidecar through
`rc-kube run` (the `rc-kube` binary mount already exists in lazy mode), or
report Docker from the `rc-kube` container by probing the socket. This draft
recommends the first.

**Question (R5), decided in section 12.** One-shot init containers (`mount-block`, `format-block`,
`mount-docker-data`) keep their subcommands. They run to completion before
the host starts and need no states. Confirm they stay out of `rc-kube run`.

## 7. Manager side

Each Feature gets one renderer under
`internal/k8s/podspec/features/<feature>`, next to the existing `blockmount`.
A renderer takes the enabled Feature (name and mode) and the Pod intent, and
returns its Pod changes (volumes, mounts, ports, resource claims) plus its
manifest entry. It never reads manager config for the mode.

```go
// Package docker renders the Docker Feature into a Workspace Pod.
package docker

// Render returns the Pod changes and the manifest entry for one enabled
// Docker Feature.
func Render(feature runtimedef.EnabledFeature, intent Intent) (podspec.Patch, *podmanifest.Docker, error)
```

A table test runs every renderer over every mode and asserts:

- `status.runtime.features` and the manifest entries match one to one: each
  enabled Feature has exactly one entry with the same mode, and no entry
  exists without an enabled Feature.
- Two Workspaces that can claim the same WarmPool Pod get byte-identical
  manifests.

## 8. Mapping of existing in-Pod parts

| Today | Module | Container | Feature | Probe | Required |
| --- | --- | --- | --- | --- | --- |
| `serve`: Supervisor and local socket | `supervisor` | `rc-kube` | core | none | yes |
| `serve`: `PrepareServices`, resident services | `services` | `rc-kube` | core | none | yes |
| `serve`: shell activation, edit-session baseline, initialize actions | part of `supervisor` start | `rc-kube` | core | none | yes |
| `serve`: health listener (`internal/rckube/opsserver`) | `opsserver` | `rc-kube` | core | none | yes |
| `serve`: SPIFFE source (`--spiffe-*`, `--gateway-spiffe-id`) | `dataplane-identity` | `rc-kube` | `dataPlane` | SPIFFE socket or files | yes |
| `serve`: `--execd-listen` | `execd` | `rc-kube` | `dataPlane` | none | yes |
| `serve`: `--data-plane-listen` | `envd` | `rc-kube` | `dataPlane` | none | yes |
| `serve`: `--ssh-listen` | `ssh` | `rc-kube` | `dataPlane` | none | yes |
| `docker-lazy`: proxy and dockerd | `docker` | `docker` | `docker` | per mode (section 4) | yes |
| `docker-lazy`: `--block-device` format and mount | `docker-block` | `docker` | `docker` (Block storage) | block device | yes |
| `docker-lazy`: `nvidia.EnsureSpec` | `gpu-cdi` | `docker` | `gpu` | NVIDIA or VFIO nodes | yes |
| LXCFS bind mounts (manager-only today) | `lxcfs` | `rc-kube` | core | `fuse.lxcfs` mounts | no |
| `serve-device`: lifecycle and hardware gRPC, x86sim driver | `device` | `device` | core of Device Pods | none in M4 | yes |

**Question (R6), decided in section 12.** `--data-plane-insecure` runs the listeners without any
SPIFFE mode, so it is not a Feature mode. This draft treats the listeners as
`dataPlane` Modules and the insecure switch as a listener setting. Confirm,
or make the listeners core Modules that only `dataplane-identity` depends
on.

**Question (R7), decided in section 12.** Lazy Docker starts dockerd on the first client connection,
long after startup. The `docker` Module is `Running` once the proxy listens
and its Probe passed. A later dockerd start failure moves it to `Failed`.
Because it is required, the container then exits. Today the proxy logs the
error and keeps listening. Confirm the new behavior.

## 9. Slices

Each slice is one pull request. Every slice keeps the kwok API-call counts
unchanged (`test/e2e/kwok` bench with audit counting), because the design
adds no Kubernetes calls.

### P0: `rc-kube modules --probe`, report only

Add the probe catalogue, `Host`, `Facts`, and the `modules --probe` command.
Nothing else changes. Given `--features` (the JSON of
`status.runtime.features`), it also prints a verdict per Feature.

- Tests: unit tests with a fake `Host` (temporary root, fake `Kernel`) for
  every probe, each mode passing and failing.
- Done when: the command runs in a kind cluster and in a shared staging
  cluster (`<cluster>`), and each claim/node mismatch it finds is written
  down as an issue.

### M1: render the decided GPU and SPIFFE mode (bug fix, test-first)

- Write failing tests first: a plan whose GPU mode differs from what manager
  config implies, and a plan whose Data Plane mode differs from what
  `PodCertificateSigner` implies. Each test asserts the rendered Pod follows
  the plan. Put a `ROOT CAUSE:` comment above each.
- Fix `PlanGPU` and `dataPlaneSPIFFEWiring` to take the mode from
  `Plan.Features`.
- Done when: no Pod rendering path reads manager config for a Feature mode.
- **Question (R8), decided in section 12.** Confirm the expected rendering per GPU mode first.
  `HostDevice` and `NVProxy` may need different Pod changes on some runtime
  builds; today both get the same DRA claim.

### M2: Pod Manifest, Module host, and core Modules (no behavior change)

- The WarmPool controller replaces a WarmPool Pod whose termination message
  reports a required Module failure (R10).
- Add `internal/common/podmanifest` and `internal/rckube/module` (registry,
  graph check, ordering, states, termination message, `/healthz` gating,
  `rc-kube modules`, `/modules`).
- Wrap the Supervisor, services, ops server, and the Data Plane servers as
  Modules. `serve` builds them from its current flags.
- Tests: host unit tests for cycles, unknown names, cross-container edges,
  reverse stop, start timeout, dependency blocking, and a termination
  message that stays under 4 KiB. kind e2e: a Workspace Pod reports every
  Module `Running`.
- Done when: `rc-kube modules` lists the core and Data Plane Modules, and the
  manager decodes the table from a failed container.
- As built:
  - The Module host is `module.Runner` (`NewRunner`), not `NewHost`, so
    `module.Host` keeps meaning the Probe boundary.
  - `PrepareServices` stays a step before the Runner. It must clear the
    service variables before any Module runs, and its result configures the
    Supervisor that the Supervisor and Data Plane Modules share. The
    `services` row of section 8 is part of the `supervisor` Module.
  - Shell activation, the edit-session baseline, and initialize actions are
    separate core Modules (`shell-activation`, `edit-session`,
    `initialize-actions`), so the table names the step that failed.
  - A core Module whose flag is absent is `Disabled` with reason
    `NotConfigured`. A manifest Module that is off keeps `NotInManifest`.
  - The termination table adds `"cause"`, the required Module that ended the
    run. The WarmPool controller replaces a Pod whose container exited
    non-zero with a `cause` (R10). `RuntimePodDiagnosis` turns that table
    into one line naming the Module, its state, and reason, and drops the
    table of any other exit, so the raw table never reaches a condition.
  - `--manifest` owns only the Data Plane flags in M2. Core flags such as
    `--health-listen` stay flags.
  - R7 is data: `Registration.AfterRunning`. The zero value
    `FailureEndsRun` makes a required Module's failure after Running end the
    run like a Start failure (reverse stop, table with `cause`, non-zero
    exit). Every M2 Module keeps it, which is what `serve` did before.
    `FailureReported` is for Feature Modules that restart their own daemon,
    such as Docker in M3.

### M3: Docker Module

- Lazy dockerd, the Block volume, and GPU CDI become `docker`,
  `docker-block`, and `gpu-cdi`. The manifest gates GPU CDI. A failed
  `EnsureSpec` is a `Failed` Module, not a stderr line.
- Tests: fake `Host` with and without NVIDIA nodes; kind e2e with a Docker
  Workspace, and with a GPU claim on a host without device nodes, which must
  report `CapabilityMissing`.
- Done when: `docker-lazy` is a thin wrapper over the host.
- As built:
  - The Docker sidecar runs `rc-kube run --container=docker
    --manifest=... -- <dockerd command>`. `docker-lazy` is removed, not
    wrapped: nothing rendered it once the sidecar switched. Eager and lazy
    dockerd both go through the `docker` Module; lazy is the `lazy` field of
    the Docker entry (R4).
  - The Docker entry of the Pod Manifest carries `mode` (the Docker mode the
    runtime plan decided), `lazy`, `socket`, `daemonSocket` and `group`
    (lazy only), `dataRoot` and `blockVolume`, and `gpu`. `Decode` rejects
    an entry that does not validate.
  - There is no `docker-block` Module. Only the mount-docker-data sidecar
    holds the raw device; the docker sidecar sees a mounted ext4 file
    system. The `docker` Module Probe checks that `dataRoot` is a mount of a
    block device (`block-mount` Probe) when `blockVolume` is set.
  - `gpu-cdi` runs only when the entry has `gpu`, which the manager sets
    only when the GPU reaches the sidecar through a DRA claim. Extended
    resource GPUs are attached to the runtime container only, so the docker
    sidecar no longer writes a CDI spec for them. A failed or empty
    `EnsureSpec` fails `gpu-cdi`, which blocks `docker`.
  - `docker` uses `AfterRunning: FailureReported`: a dockerd crash after
    Running makes the Module `Failed` (reason `Exited`) until a restart
    with bounded backoff (1s doubling to 30s) brings it back. A first eager
    start that fails is a Start failure and ends the run.
  - The Module table of the docker sidecar is served on its own local
    socket by `rc-kube run`, which answers only `ping` and `modules`; it is
    not a Module.
  - The mode Probes include the cgroup v2 Probe. A Kata guest that mounts
    cgroup v1 fails it, so check the guest cgroup version before enabling
    Docker on Kata.
  - No `NewFormatBlockContainer`: nothing renders `format-block` since the
    mount-docker-data sidecar replaced that init container.
  - RendererVersion is 2 (R9). The kind e2e does not cover the GPU claim
    case: Kind has no DRA driver.

### M4: Device Module

- `serve-device` logic moves into `internal/datad/deviceserver` as the
  `device` Module.
- Tests: the current `serve_device` tests move with it; kind or kwok e2e for
  a Device Pod.
- Done when: Device Pods report through the same table.
- As built:
  - The x86sim Device container runs `rc-kube run --container=device
    --manifest=...`. `serve-device` is removed, not wrapped. Device Pods of
    other drivers, or without an rc-kube image, still run their image
    entrypoint and have no manifest.
  - The `device` Module lives in `internal/datad/deviceserver`, next to the
    gRPC servers and the x86sim driver it serves. The boundaries test allows
    `datad` to import `internal/rckube/module` (rule P4), and `rckube` must
    not import `datad` (rule P3), so the Module cannot move under
    `internal/rckube`. The registration is in `cmd/rc-kube/run.go`: one core,
    required Module with the default `FailureEndsRun`.
  - The Device entry of the Pod Manifest carries the lifecycle listener and
    token path, the hardware listener and token path (only when the Pod
    mounts an access token), `autoStart`, `pauseWhenReady` (warm Pods), and
    the `x86Sim` settings: model, runtime build, fidelity, display port,
    foldable, and asset links. `x86Sim` is required, as x86sim is the only
    driver with a Module. Device Pods set the manifest fingerprint to the
    plan fingerprint, because one manifest covers their only rc-kube
    container. The manifest has no unauthenticated mode, so the
    `--allow-unauthenticated` flag and the `RC_DEVICE_*` and `RC_X86SIM_BIN`
    fallbacks of `serve-device` are gone. The manager still sets the
    `RC_DEVICE_*` variables for images that run their own entrypoint.
  - The Device container keeps the `RC_KUBE_INIT` and image wrapper hooks of
    `ensureContainerInit`, as `serve-device` did. The Docker sidecar keeps
    plain tini.
  - The x86sim image runs as a non-root user that cannot create `/run/rc`,
    so the Device Pod mounts an EmptyDir there, and `rc-kube modules` works
    with its default socket.
  - A failed guest auto-start is not a Module failure. It is written to the
    container output, and DeviceLifecycleService reports the guest state, as
    before; the controller can start the guest again.
  - A DeviceWarmPool replaces a warm Pod whose Device container last exited
    with a Module table that names a `cause`, as the WorkspaceWarmPool does
    (R10).
  - The Device controller has no Pod failure diagnosis like
    `RuntimePodDiagnosis`. While the Device Pod is not Ready, RuntimeReady now
    appends the one line of `podmanifest.DescribeTermination`, which
    `RuntimePodDiagnosis` also uses.
  - A Device claims, and a DeviceWarmPool keeps, only a warm Pod whose pool
    key and Pod Manifest match the plan (`WarmPodMatchesPlan`): an equal
    manifest, lifecycle listener and token path included. The hardware
    listener and
    `pauseWhenReady` are settings of the warm Pod, not of the plan, so they
    are not compared.
  - A Device whose plan enables the gpu Feature also gets a `gpu` entry with
    the decided mode, so the manifest entries match `status.runtime.features`
    one to one (section 7). The Device container has no `gpu-cdi` Module, so
    the entry only records the mode.
  - R1: the Device entry of the manifest, without the warm Pod settings,
    joins the plan fingerprint through `Workload.SettingsDigest`, so a
    DeviceDefinition change to an x86sim setting (model, runtime build,
    fidelity, display port, foldable, asset links) follows the update
    policy. Devices without the device Module pass no digest and keep their
    fingerprint.
  - RendererVersion is 3, so running Device Pods follow the update policy and
    version 2 warm Device Pods are recycled. The fingerprint is shared, so
    Workspace Pods move once too; the golden files change only in their
    fingerprints.
  - The kind e2e runs the Device on the e2e runner image, as Kind has no
    x86sim image: the `device` Module is Running and only the guest boot
    fails. The kwok e2e checks the rendered `rc-kube run` command.
  - The kwok lifecycle bench is unchanged: 6.8 REST per Workspace operation,
    sequential and concurrent, the same as M2 and M3.

### M5: Feature renderers write the manifest

- Add `internal/k8s/podspec/features/<feature>` renderers. The manager passes
  `--manifest` and `--container`, and switches entrypoints to `rc-kube run`.
- Delete the old subcommands and the flags that the manifest owns.
- Tests: the one-to-one test from section 7; the WarmPool identical-manifest
  test; golden Pod tests (`internal/objects/workspaces/testdata/runtime/`)
  show the change as a reviewed diff.
- Done when: no Module reads a legacy flag.

- As built:
  - `internal/k8s/podspec/features/dataplane`, `docker`, and `gpu` each
    export `Render(feature, intent)`. Each returns the manifest entry, and
    `dataplane` and `docker` also return a small Patch (ports, volumes, and
    mounts for the Data Plane; the dockerd command, startup probe, and
    security context for the sidecar). A renderer cannot return a
    `podspec.Patch`, because `podspec` imports the renderers; so `podspec`
    applies each Patch where it builds the container. The `gpu` renderer
    has no Patch: GPU Pod changes still come from the GPU resource plan
    (R8). The Docker storage volumes and `mount-docker-data` stay in
    `podspec` (R5).
  - `podspec` renders once per Pod (`renderFeatures`) and passes the same
    encoded manifest, with `--container`, to the runtime container and the
    Docker sidecar. A Feature without a renderer, a Docker Feature without
    Docker config (or the reverse), and a Data Plane on a runtime that does
    not resolve the `dataPlane` Feature are render errors. Before M5, a
    Data Plane config on a non-Linux runtime rendered flags that the
    identity Module then rejected at start.
  - The manifest gains a top-level `gpu` entry, so each enabled Feature has
    exactly one entry. The `docker.gpu` field becomes `gpu.dockerCdi`: the
    sidecar writes its CDI spec only for HostDevice or NVProxy, and only when
    the sidecar receives the GPU claim.
  - The manifest fingerprint is the Resolved Runtime fingerprint
    (`status.runtime.fingerprint`), as for Device Pods. A WarmPool Pod is
    claimed only when its runtime manifest carries the fingerprint of the
    Workspace, so two Workspaces that can claim the same warm Pod render
    byte-identical manifests.
  - The runtime container runs `rc-kube run --container=rc-kube
    --manifest=...`. `rc-kube serve` is removed, not wrapped, and so are
    the flags the manifest owns: `--execd-listen`, `--data-plane-listen`,
    `--ssh-listen`, `--spiffe-socket`, `--spiffe-credential-dir`,
    `--gateway-spiffe-id`, and `--data-plane-insecure`. The runtime settings
    that are not Features (socket, state dir, health listener, transcript
    scope, services, initialize actions, activation file, edit session)
    stay flags of `run`, accepted only with `--container=rc-kube`. The
    Wayland runner wrapper and the Windows runner default command take
    `run`.
  - R1: Docker `lazy` now joins the plan fingerprint, so toggling it
    follows the update policy. A test changes each non-mode manifest
    setting (lazy, block storage, registry mirror, gateway SPIFFE ID, SPIFFE
    socket dir and file, PodCertificate signer, SSH, execd port, envd,
    insecure) and checks that the plan fingerprint changes.
  - R1, follow-up fix: the update policy reads the Resolved Runtime
    fingerprint, not the Pod plan fingerprint, so the manager config
    settings of the manifest (Docker `lazy`, registry mirror, and storage
    volume mode; Data Plane gateway SPIFFE ID, SPIFFE socket dir, and
    PodCertificate signer) are also resolver inputs (`Input.Settings`).
    Before, a change to one of them resolved to Keep while the Pod plan
    fingerprint changed, and the controller replaced an idle Pod whose
    definition says `Pin`. Now the change makes the Workspace `Outdated`,
    and `Pin` keeps the Pod. Settings from the Workspace spec, such as the
    SSH listener, still replace an idle Pod under any policy. The
    fingerprints of Docker and Data Plane Workspaces change once, so those
    Pods follow the update policy without a `RendererVersion` bump; Device
    fingerprints do not change.
  - R6: `--data-plane-insecure` is now the `development.insecureDataPlane`
    manifest field, written only by `dataplane.RenderInsecure`.
  - R9: RendererVersion is 4. The golden files change in their
    fingerprints, the runtime command (`serve` to `run`), the two leading
    `--container` and `--manifest` args, the Docker sidecar manifest (now
    with the fingerprint and the `gpu` entry), and the Docker config of the
    plan (no `Mode` or `GPU`; the mode comes only from the Feature). The
    `fingerprint-unchanged` case resolved to `ReplaceWhenIdle` with its old
    recorded fingerprint and was pinned to the new one.
  - The kind e2e checks that the runtime container runs `rc-kube run
    --container=rc-kube` and that the runtime and Docker sidecar manifests
    carry the Resolved Runtime fingerprint and one entry per enabled
    Feature. The kwok e2e checks the rendered command.
  - The kwok lifecycle bench is unchanged: 6.8 REST per Workspace operation,
    sequential and concurrent, the same as M2, M3, and M4.

**Question (R9), decided in section 12.** M5 changes Pod args, which ADR 0016 does not count in the
plan fingerprint. Decide whether M5 bumps `RendererVersion` so running Pods
are replaced when idle, or new Pods pick it up naturally.

## 10. Deferred

Each deferral gets a `TODO:` marker at its site when the code lands.

- **Live reload.** A Pod annotation plus a downward API volume file could
  change the manifest without a new Pod, for reloadable Modules only. Pod
  args are immutable, and ADR 0016 already replaces Pods when the plan
  changes. Trigger: a Feature whose mode must change without a Pod
  replacement.
- **`FeaturesReady` Workspace condition.** A condition that summarizes Module
  states for every Workspace. Trigger: a client or controller that must act
  on an optional `Unavailable` Module without pulling `rc-kube modules`.
- **Health streams.** A Running Module that breaks without its `Serve`
  returning (for example GPU Xid errors, as device plugins report
  `Unhealthy`). Trigger: a real report of a Running GPU that silently broke.
- **Replacing `bo`.** Use `errgroup` with `signal.NotifyContext` in the outer
  shell. This is a separate cleanup; `bo` v1.1.1 also blocks a second failing
  Runnable on an unbuffered channel (research 6).

Not planned: version-gated client behavior. Clients read Module states, not
`rc-kube` versions (the E2B SDK pitfall, research 5).

## 11. Proposed terms

Ready to paste into the "Runtimes, Capabilities, and Features" section of
`docs/TERMS_AND_CONCEPTS.md`. Link the section intro to this note.

```markdown
### Pod Manifest

**Proposed.** The document the manager renders from a Workspace Plan to tell
`rc-kube` which Modules run in each container of a Pod, and in which mode.
It holds no secrets and only values that the WarmPool claim match covers.

*Avoid*: Pod config, runtime manifest.

### Module

**Proposed.** One part of `rc-kube` inside a Pod that can be checked,
started, and reported, such as the Docker daemon proxy or an SSH Data Plane
listener. A Feature can need several Modules. Core Modules belong to no
Feature and always run.

*Avoid*: plugin, unit, service, Feature.

### Probe

**Proposed.** A read-only check a Module runs before it starts. It verifies
that the host provides what the Runtime Definition claims for the decided
mode, and reports the facts it observed.

*Avoid*: health check, condition.

### Module State

**Proposed.** Where a Module is in its life in one container run:
`Disabled` (not in the Pod Manifest), `Unavailable` (cannot run here),
`Starting`, `Running`, or `Failed`. Each state except `Starting` and
`Running` has a reason from a closed set.

*Avoid*: status, phase.
```

The existing Feature entry lists "module" under *Avoid*. Keep it there: a
Feature is not a Module.

## 12. Decisions

The owner accepted these answers on 2026-12-25.

- **R1** The manifest takes Feature modes from `Plan.Features` and the other
  settings (listen ports, the gateway SPIFFE ID, images) from manager config.
  Those settings join the plan fingerprint inputs, so a change to them follows
  the update policy instead of never rolling out.
- **R2** A package that builds one Module uses `NewModule` and
  `NewModuleParams`. `NewXxxModule` is only for packages that build several
  Modules, such as `internal/datad/dataplane`.
- **R3** `/modules` is served only on the local supervisor socket and through
  the Data Plane. The TCP health listener keeps only `/healthz`.
- **R4** dockerd always runs through `rc-kube run`. Lazy start is a setting of
  the Docker Module, so every container has a Module host.
- **R5** One-shot init containers (`mount-block`, `format-block`,
  `mount-docker-data`) keep their subcommands and stay outside `rc-kube run`.
  On the manager side, each one is built by a constructor in one
  `containers.go` file (`NewMountBlockContainer`, `NewFormatBlockContainer`,
  `NewMountDockerDataContainer`), so a reader finds every one-shot container
  and its arguments in one place.
- **R6** `--data-plane-insecure` becomes a typed, development-only manifest
  field outside Features, with a `NOTICE:` that it is a security boundary.
- **R7** Only Probe and Start failures exit the container. A failure after
  Running restarts the daemon inside the Module and marks it Failed, so a
  Docker problem does not end the user's shell.
- **R8** M1 makes the decided GPU mode reach the renderer and keeps today's
  rendering for each mode. It is done only after both GPU paths are tested:
  gVisor `nvproxy` and HAMi vGPU, each with a unit test on the rendered Pod
  and a run on a cluster that has the runtime. A path that no available
  cluster offers is reported as untested, not as passing. Different rendering
  per mode is a later slice that needs evidence from a runtime that requires it.
- **R9** M5 bumps `RendererVersion`, because changed Pod args change the
  rendered Pod, so existing Pods follow the update policy.
- **R10** The WarmPool controller replaces a WarmPool Pod whose termination
  message reports a required Module failure. This is part of M2.
- **R11** The research note is committed next to this note as
  [`2026-12-25-pod-modules-research-note.md`](2026-12-25-pod-modules-research-note.md), and this
  note links it.
