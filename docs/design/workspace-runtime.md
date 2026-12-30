# Workspace runtime v1 design

Status: Accepted design baseline

Terminal runtime recovery and execution safety are documented in
[Workspace runtime recovery](workspace-runtime-recovery.md).

This document specifies the first Workspace runtime for rc. It records the
resource boundaries, lifecycle rules, CLI behavior, and implementation order
agreed before API scaffolding begins. The example resource shapes are
directional; exact Go field nesting and validation markers remain implementation
work.

## Goals

- Represent a coding environment as a persistent development machine rather
  than one disposable Pod per command.
- Run multiple concurrent coding agents and arbitrary commands in that machine.
- Keep processes alive when an attached terminal disconnects.
- Reconnect multiple terminal clients to one live process.
- Reuse prepared user-level toolchains without reinstalling them for every
  Workspace.
- Combine multiple Worktrees, configurations, and credentials in one
  same-namespace trust boundary.
- Allow an running in a Workspace to use `rcctl` to configure other
  Environments and Workspaces and dispatch more processes.

## Non-goals

The first version will not:

- hot-plug a new PVC into a running Pod;
- store a complete Linux root filesystem in a PVC;
- restart or reconstruct an process after its runtime Pod is lost;
- isolate credentials from other processes in the same Workspace;
- write directly to a Repository parent volume;
- resolve mutable image tags to digests;
- retain Environment revision history;
- fall back to a copy Job when a StorageClass cannot clone PVCs; or
- create Services or Ingresses for processes running in a Workspace.

## Resource model

The new resources use `workspaces.rc.ayaka.io/v1alpha1`.

```text
WorkspaceEnvironment
  current PVC ─────── clone ──────┐
  draft PVC                       │
                                  ▼
Repository ── clone ── Worktree ── Workspace
                                      │
Credential / AgentCredential ─────────┤
ConfigMap / Secret ───────────────────┤
                                      │
                                      ├── WorkspaceExec
                                      ├── WorkspaceExec
                                      └── WorkspaceExec
```

A process may instead target the draft of a Workspace Environment. This
allows `env edit` and `env exec` to reuse the same process and terminal runtime.

All resource references are same-namespace. This matches Secret references and
the Kubernetes restriction that PVC clone sources and targets share a
namespace.

The Kubernetes kind is `WorkspaceEnvironment`, with plural
`workspaceenvironments`. Its kubectl short name is `env`; the user-facing CLI
also uses `rcctl env`.

## Runtime programs

rc is split into three programs:

- `rc-controller` runs the Kubernetes controllers and webhooks. The existing
  Kubebuilder manager entry can continue to build this binary without moving
  the scaffolded manager files.
- `rc-kube` runs inside Workspace and Environment editor Pods. It supervises
  processes, owns PTYs and transcripts, and serves local attach requests.
- `rcctl` is the user-facing CLI. It is also present in the Workspace image so
  a running agent can manage rc resources in its namespace.

`rc-kube` exposes a Unix socket inside its Pod. It does not expose a Service or
add an rc-specific network authentication or TLS layer. `rcctl` reaches the
socket by using Kubernetes Pod exec to invoke a thin `rc-kube process attach`
bridge. Kubernetes authorization on Pod exec is the access boundary. A
disconnected bridge does not own or stop the supervised process.

## Runtime images

rc publishes three core images under one product path:

- `ghcr.io/nekomeowww/rc/controller` contains the distroless manager;
- `ghcr.io/nekomeowww/rc/rc-kube` contains only a static `rc-kube` and a static
  `tini`. The controller injects them into Linux runtime Pods; and
- `ghcr.io/nekomeowww/rc/runner` contains `rc-kube`, `rcctl`, the shell, Git,
  certificates, SSH, the LobeHub CLI (`lh`, `lobe`, and `lobehub`), and the
  system tools required by runtime processes.

The runner image is shared by blank Workspace runtimes, Repository bootstrap
and Exec Jobs, and ordinary Worktree bootstrap Jobs. A generated Worktree that
reuses its cloned Repository root is initialized in the consuming Workspace Pod
with the controller's runner image, avoiding a second Pod and iSCSI attach cycle
for a one-second checkout. User-configured Workspace lifecycle actions still run
in the Workspace runtime image so they see the same toolchain. Workspace
Environment images may extend or replace the runner image. A Linux image does
not need `rc-kube` or `tini`; see [Injected rc-kube](#injected-rc-kube).

Controller, rc-kube, and runner images from one release use the same version
tag. Release manifests pass the corresponding runner and rc-kube images to the
controller explicitly; runtime Pods do not follow an unrelated `latest` tag.

### Injected rc-kube

The controller writes the `rc-kube` command lines of a runtime Pod for its own
version. On Linux it therefore also supplies the binary, as
[ADR 0010](../adr/0010-inject-rc-kube-from-the-controller.md) records. The
manager flag `--rc-kube-image` selects the rc-kube image. Its default is the
image of the controller release; a development build uses `latest`.

Every Linux Workspace runtime Pod and WorkspaceEnvironment editor Pod starts
with the init container `rc-kube-install`. It runs
`rc-kube install /opt/rc/bin`, which copies `rc-kube` and `tini` into an
emptyDir. The runtime container and every Workspace initializer container
mount that emptyDir read-only at `/opt/rc/bin`. `serve`, lifecycle
initializers, the `beforeStop` hook, the readiness probe, and Pod exec run
`/opt/rc/bin/rc-kube`. The socket, the state directory, and the home layout do
not change.

As PID 1, `rc-kube run --container=rc-kube` starts itself under the `tini` next to it. An image
with its own init system sets `RC_KUBE_INIT`; `rc-kube run --container=rc-kube` then runs
`$RC_KUBE_INIT <rc-kube path> run <arguments>` instead. An image built
before injection that put an `rc-kube` script on `PATH` keeps that start
sequence. On Linux, `rc-kube` also puts its own directory first on `PATH` for
the processes that it starts, so `rc-kube process touch` works in an image
without `rc-kube`. A process that replaces `PATH` can call
`/opt/rc/bin/rc-kube` directly.

The plan fingerprint does not include the rc-kube image, so a controller
upgrade does not replace a running Pod; the next runtime Pod gets the new
`rc-kube`. The controller reads the executable of an existing Pod from the
Pod, so a Pod from an older controller keeps using the `rc-kube` of its image
until it is replaced. Editor Pods get injection when they are next created.
Windows and Darwin runtimes still use the `rc-kube` of their image or VM.

The plan fingerprint includes the runtime image as `status.runtimeImage`
records it, not the desired image. An image change thus never replaces a
running Pod.

The offline transcript reader that `rcctl` creates for a suspended Workspace
still runs `rc-kube transcript` from the Workspace image, because `rcctl` does
not know the rc-kube image of the controller.

## Workspace Environment

A Workspace Environment is a reusable source for a Workspace runner image and
the persistent `/home/agent` toolchain state.

The runner image supplies the base operating system, shell, certificates, and
system libraries. The Environment volume supplies user-level tools and
configuration such as prototools installations, Node.js, Python, Rust, package
caches, and agent configuration. The image value is used exactly as written;
rc does not resolve tags to OCI digests.

### Current and draft state

An Environment maintains at most two volumes:

- `current` is the source cloned by new Workspaces.
- `draft` is a mutable copy used by Environment edit processes.

The lifecycle is:

1. Creating an Environment establishes a blank current state using its image
   and storage configuration.
2. The first `env edit` or `env exec` after a commit clones current into draft.
3. An editor Pod mounts draft at `/home/agent` and runs `rc-kube`.
4. Edit and exec operations create processes targeting the draft.
5. `env commit` is rejected while a draft process is active.
6. A successful commit stops the editor Pod, waits for the draft filesystem to
   unmount cleanly, promotes draft to current, increments the content revision,
   and deletes the previous current PVC.

Leaving an `env edit` shell does not discard draft. A later edit or exec resumes
from the same draft until it is committed or the Environment is deleted.

An Environment keeps only its latest committed revision. Existing Workspaces
are independent clones; they continue using the state from which they were
created and report `Outdated` after a later Environment commit. rc does not
update them automatically.

PVC cloning is a required storage primitive, not an optimization. Source and
target StorageClasses must support cloning and use compatible volume modes. If
they do not, Environment draft creation or Workspace creation fails with an
explicit condition and reason. rc never falls back to a copy Job.

Repository, Worktree, Environment, and Workspace Pods use the same UID, GID,
and fsGroup (`1000`) for persistent storage. They set
`fsGroupChangePolicy: OnRootMismatch`, so a clone whose root ownership already
matches does not trigger a recursive ownership walk. This is required for
small-file-heavy repositories on network filesystems, where an unnecessary
recursive chmod/chown can dominate startup time.

The editor Pod remains available for ten minutes after its final process exits
so a coding agent can issue consecutive `env exec` commands without repeated
cold starts. The timeout is configurable, and zero disables automatic editor
suspension. Suspending the editor never deletes draft.

The default Workspace image runs as the non-root `agent` user and includes the
`sudo` executable, but it does not contain a passwordless sudoers rule. Normal
Workspace runtime Pods also disable privilege escalation and drop all Linux
capabilities, so processes cannot use `sudo` or become root.
A change to how rc renders the runtime Pod, such as its security policy,
reaches running Pods only when the renderer version
(`runtimedefinition.RendererVersion`) changes on purpose. That version is part
of the plan fingerprint, so the change then rolls each idle runtime Pod
through the guarded replacement path below.

Environment editor Pods are the explicit exception. They inject a temporary,
root-owned sudoers rule for `agent` and permit the supervisor container to use
the `sudo` setuid helper. This gives `env edit` and `env exec` passwordless root
without making the Pod privileged. The rule exists only in an editor-scoped
ephemeral volume and is never stored in the image or Environment PVC.

Changes to the container root filesystem do not survive editor Pod replacement
and are not part of an Environment commit. Durable system packages therefore
belong in the runner image; tools installed below `/home/agent` persist in the
Environment volume.

### Environment CLI

The initial command surface is:

```text
rcctl env create <name>
rcctl env edit <name>
rcctl env exec <name> [--] <command> [args...]
rcctl env commit <name>
rcctl env stop <name>
rcctl env delete <name>
```

`env edit` creates a terminal process running a shell. `env exec` creates
a non-terminal process, waits for it to finish, streams stdout and stderr,
and returns the command's exit code. Both survive client disconnect through the
same rules as Workspace processes and receive an rc process ID. `env stop`
stops an idle editor without deleting draft and is rejected while a draft
process is active. Environment edit and exec operations do not select a
Credential unless the caller explicitly requests one.

## Workspace

A Workspace is a persistent development machine. It owns one mutable home
volume, one runtime Pod while running, persistent process transcripts, and
references to its code, configuration, and credentials.

### Environment and filesystem

`environments` is optional. It lists at most one Home environment and any
number of Prefix environments; one entry can be the `default`, which must be a
Prefix environment because the Home environment is always active. The
controller pins every entry to the environment's current revision in
`status.environments` when it first resolves it, with the path it used
(`materialization`); a later revision never changes a pin. A second Home
entry, a Home `default`, an environment for another OS, or a Prefix overlay
mounted outside `/opt/rc/envs/<name>` keeps the Workspace from starting, with
`MultipleHomeEnvironments`, `DefaultHomeEnvironment`, `EnvironmentOSMismatch`,
or `EnvironmentMountPathConflict` as the `Ready` reason. So does a Home
revision on Linux whose EnvSpec changes the system but has no captured image
(`SystemReplayUnavailable`): the runtime runs as the non-root Workspace user and
cannot replay system packages, so the Environment needs `distribution.image`.
The Environment warns about such a revision with its `SystemChangesNeedImage`
condition.

- with a Home environment, the Workspace home volume clones the pinned
  revision's PVC (`Clone`) and snapshots the runner image string: the
  revision's captured image on Linux, or else the Environment's image. A
  revision with only a captured image on Linux gives a blank home instead
  (`Image`), which a `seed-home` init container fills once from the image's
  own home, recording `.rc/seeded` in it. Runtime replacements continue using
  the captured image; a later image or revision change only makes the
  Workspace `Outdated`;
- each Prefix environment is mounted at `/opt/rc/envs/<name>` from the first
  source its pinned revision offers: a ReadOnlyMany clone of its PVC
  (`Clone`), its captured image as a read-only image volume on Linux
  (`Image`), or a PVC of the Workspace (`Replay`) that an init container fills
  once by running `rc-kube env apply` on the revision's EnvSpec, without its
  `system` part and with a scratch home, and marks with `.rc/applied`. On
  Linux the env-tools image is mounted at `/opt/rc/env-tools` for the overlay
  tools and mise. mise installs `userSpace.tools` into `.tools/` under the
  environment's directory, and the tools of a `mise` overlay's `mise.toml`
  or `.tool-versions` into the overlay's own directory. On
  Windows the replay runs as an initialize action of rc-kube;
- a Workspace cloned through the removed `environmentRef` keeps its home and
  captured image without `environments` or `storage`. Its home does not record
  the Environment's name, so it has no entry in `status.environments`;
- without one, the Workspace receives a blank home volume and uses
  `spec.image`, or the rc base Workspace image when `spec.image` is empty. The
  base contains `rc-kube`, `rcctl`, a shell, Git, CA
  certificates, Node.js with Corepack, common build and archive tools, and the
  proto and mise tool-version managers. It does not promise Python, Rust, or
  another language toolchain.

Activation is switchable per shell. `rc-kube run --container=rc-kube --activation-file` reads a
JSON runtime activation: the Home environment's activation and, for each Prefix
environment, its variables, `pathPrepend` entries, and shell hooks, plus the
default. Before it creates a runtime Pod, the controller renders this file
from the pinned revisions into the `<workspace>-environments` ConfigMap, with
the builder configs of replayed environments, and mounts it at
`<run>/environments`. Darwin Workspaces do not support environments yet. With
the file, rc-kube writes
`<run>/env/`, which is `/run/rc/env` on Linux:

- `envs/<name>/activate.sh` and `activate.ps1`, which apply the initial or
  inherited Prefix environment variables, `PATH` entries, and shell hooks on
  shell startup, saving replaced values in `RC_ENV_SAVED_<VAR>` so later
  `enva` switches restore them cleanly;
- `activation.json`, the `RuntimeActivation` metadata read by the `enva` CLI
  (installed as a multi-call symlink alongside `rc-kube` on `PATH`), which
  provides `enva shell [NAME[,NAME...]]`, `enva run NAME[,NAME...] -- CMD`,
  `enva env [NAME[,NAME...]] [--shell posix|fish|pwsh|--json]`,
  `enva list [--json]`, and `enva status [--json]` across all shells and
  non-interactive commands;
- `profile.sh` and `profile.ps1`, thin shell startup hooks that restore
  `PATH` after a login shell reset and run the Home and active environment
  shell hooks. The runner image sources `profile.sh` from
  `/etc/profile.d/zz-rc-env.sh` and `/etc/bash.bashrc`, and rc-kube sets
  `ENV` for `sh`.

rc-kube also applies the Home activation and the default to its own
environment. Processes started without a shell, such as a WorkspaceExec
command or a service, therefore start with the same variables as a new shell.

The image of a blank Workspace can change; see
[ADR 0011](../adr/0011-workspace-image-upgrades.md). A change of `spec.image`,
or of the controller's base image when `spec.image` is empty, applies when the
controller creates the next runtime Pod, usually at the next start after a
suspend. A running Pod keeps its image, and the Workspace reports
`Outdated=True` with reason `ImageChangePending`. Before it creates the new Pod,
the controller writes the new image to `status.runtimeImage`. The home volume
does not change. To roll back, set the earlier image again.

The stable filesystem layout is:

```text
/home/agent                         persistent home, tools, caches, agent state
/workspace/<mount-name>             Repository or Worktree mounts
/run/rc/credentials/...             temporary credential material
/run/rc/processes/<process-id>/...  per-process temporary configuration
```

Mount names and paths are unique. By default, a `--repo foo` shortcut names its
mount `foo`; a collision requires an explicit mount name. User-selected code
paths remain beneath `/workspace`; they cannot replace the home or rc runtime
paths. A Workspace may set a default working directory, and an process
may override it with `--cwd`. When neither is set, the process starts in
`/workspace` rather than guessing a primary repository.

### Repository and Worktree mounts

A Repository parent is synchronized, authoritative source state. It is never a
normal writable code mount:

- an existing Worktree is mounted read-write;
- a Repository may be mounted only through an explicit read-only operation; and
- the `--repo <name>` shorthand, when constructing or explicitly mounting
  topology, creates a new Worktree and mounts it read-write.

Repository and Worktree selectors are repeatable. Selecting a Repository and
an existing Worktree belonging to it creates two independent mounts; neither
silently replaces the other.

An automatically created Worktree starts from the Repository synchronized ref
on a unique `rc/<workspace>/<mount>` branch. It remains an ordinary Worktree
resource and is not deleted automatically when its creating process finishes.
Because its PVC is already an isolated CSI clone with a complete working tree,
the generated Worktree reuses the clone root and creates only the unique branch;
it does not create a second nested checkout. Explicitly created Worktrees use
the same clone-root model and apply their requested branch or ref in a bootstrap
Job before they become ready.

One Worktree may be mounted read-write by only one running Workspace at a time.
Processes inside that Workspace may use it concurrently. Multiple Workspaces
may mount the same source read-only. The controller releases the write claim
when a Workspace suspends.

### Configuration

ConfigMap, Secret, environment variable, and projected file behavior follows
Kubernetes semantics:

- a Workspace directly references ConfigMaps and Secrets;
- updates to an already projected file are eventually reflected by kubelet;
- adding or removing a projected source changes Pod topology and requires a
  runtime replacement;
- environment values are resolved when an process starts; and
- a running process never receives environment mutations.

Credentials use Credential and AgentCredential references rather than being
copied into the home volume.

### Compute and scheduling

CPU, memory, accelerators, and scheduling belong to the Workspace runtime Pod.
All processes in a Workspace share its cgroup budget. Per-process resource
isolation is outside v1; a task requiring an independent quota uses another
Workspace.

The Workspace API can carry normal Pod resource requirements and advanced
scheduling settings such as node selection, affinity, tolerations, and
RuntimeClass. The CLI should expose common CPU, memory, and accelerator flags
and leave uncommon scheduling configuration to manifests.

`workspace create`, `run`, and `exec` expose GPU requests. `--gpu`,
`--gpu-vram`, and `--gpu-cores` set the count, device memory per GPU, and
compute percentage in `spec.gpu`. The controller owns the resource names: its
`--gpu-resource`, `--gpu-memory-resource`, and `--gpu-cores-resource` flags
map the fields to extended resources (HAMi's `nvidia.com/gpu`,
`nvidia.com/gpumem` in MiB, and `nvidia.com/gpucores` by default), so one
command works on clusters whose device plugin uses other names.
`--gpu-resource NAME=QUANTITY` is repeatable and adds a vendor-specific
Kubernetes extended resource directly. Every GPU resource goes to both runtime
container requests and limits. When a process targets an existing Workspace,
these flags are requirements: the command rejects a Workspace that does not
already provide the requested quantities instead of mutating its runtime
topology.

A runtime Pod the scheduler cannot place makes the Workspace report
`Ready=False`, reason `Unschedulable`, with the scheduler's message, instead of
`Starting`.

#### Runtime Pod metadata and priority

`spec.podMetadata.labels` and `spec.podMetadata.annotations` add labels and
annotations to the Workspace runtime Pod, for example a node-consolidation
opt-out, NetworkPolicy selectors, or cost-attribution labels. They do not apply
to Environment editor Pods, hot-mount carrier Pods, or one-shot helper Pods.
Every label and annotation that rc sets on its Pods uses an `rc.ayaka.io` or
`*.rc.ayaka.io` key prefix. Those prefixes are reserved: the CRD rejects such
keys, and the controller reports `ReservedPodMetadataKey` and keeps rc's values
if one reaches it. The controller also reports `InvalidPodMetadata` for label
or annotation syntax that Kubernetes would reject. Pod metadata is mutable, so a
change is patched onto the running Pod without a restart. The controller
records the keys it applied in an rc annotation, so it removes a key dropped
from the spec and leaves keys that other controllers set.

`spec.priorityClassName` sets the runtime Pod priority. Pod priority is
immutable, so the value is part of the plan fingerprint. A change follows
the topology rules below: it replaces an idle runtime Pod. While executions
are active, the Pod keeps running and stays Ready, and `Outdated` is True with
reason `PlanChangePending`. An empty value does not
change the fingerprint, so existing Pods are not replaced when this field is
added.
`workspace create` and `run` expose `--pod-label`, `--pod-annotation`, and
`--priority-class`.

The manager flag `--lxcfs-dir` adds read-only LXCFS file mounts to Linux
runtime Pods. The directory is part of the plan fingerprint, so a change
follows the same topology rules. An empty value does not change the
fingerprint. See
the [LXCFS guide](../content/en/guide/deploy/features/lxcfs.md).

### Start, suspend, and topology changes

A Workspace has a desired runtime state:

- `Running` ensures one runtime Pod exists.
- `Suspended` removes the runtime Pod but retains the home volume, Worktrees,
  configuration, Agent homes, process records, and transcripts.

Named Workspaces default to `Running` when created.

`rcctl workspace start` and `rcctl workspace stop` change this state. A normal
stop is rejected while a process is active. A forced stop terminates the
processes and then suspends the Workspace.

The API server can refuse the runtime Pod, the home PVC, or a hot-mount carrier
Pod on policy grounds: a ResourceQuota or LimitRange, Pod Security admission,
or an admission webhook or ValidatingAdmissionPolicy. A `Forbidden` or
`Invalid` create error sets Ready to False with reason `AdmissionRejected`,
and the message carries the API server's explanation, such as the quota and
the exceeded resource. The controller releases the holders it took for that
start and retries with a backoff that doubles from 5 seconds up to 1 minute,
so the Workspace starts without user action once the quota is freed. A spec
change retries at once. Server faults, such as an unreachable webhook, stay
reconcile errors. `rcctl workspace create`, `mount`, and `run` stop waiting
and print the message instead of waiting for Ready.

The runtime Pod records the plan fingerprint it was created from in the
`workspaces.rc.ayaka.io/plan-fingerprint` annotation: a digest of the spec
fields that shape the Pod and what they resolve to, and the renderer version.
A Pod without the annotation, such as one an older manager created or a
claimed warm Pod, adopts the current fingerprint and is neither replaced nor
`Outdated` for it ([ADR 0016](../adr/0016-resolve-one-runtime-definition-per-workload.md)).
Manager defaults, such as the rc-kube or DinD image, apply to the next runtime
Pod and do not make a running Workspace `Outdated`.

Kubernetes does not permit adding PVC volumes to an existing Pod. Environment,
Service Account, and projected-volume topology changes replace the runtime
Pod. Repository mount changes and Windows Worktree mount changes also replace
the runtime Pod. A change is rejected while processes are active unless the
caller explicitly forces termination.

Linux Workspace Pods use hot Worktree mounts
([ADR 0018](../adr/0018-hot-mount-worktrees-through-a-node-plugin.md)). The
runtime Pod carries two inline CSI volumes of the `rc-node` driver
(`hotmounts.workspaces.rc.ayaka.io`), the hot-mount bus: one at `/workspace`
and one at `/mnt/rc/worktrees`, both with `HostToContainer` propagation. Warm
pool Pods carry the same bus, so a claimed Pod can receive hot mounts.
Generated Worktrees initialized in the Workspace Pod keep their initial PVC
mount. Later Worktree mounts go through the bus.

For each set of Worktree PVCs, the controller creates a carrier Pod named
`<workspace>-hot-<hash>` on the runtime Pod's node. The carrier runs as a
non-root user with every capability dropped and passes the `restricted` Pod
Security level. It only references the PVCs so kubelet stages them on the node,
and it holds no mount itself. RWO and RWX claims share one carrier; each RWOP
claim gets its own. The carrier is owned by the Workspace and also lists the
runtime Pod as a non-controller owner, so it never outlives that Pod. When the
claim set changes, the controller starts the new carrier first and deletes the
old one only after the new one runs.

The controller writes the desired mounts into the runtime Pod annotation
`workspaces.rc.ayaka.io/hot-mounts`. `rc-node` bind-mounts each staged PVC into
the bus and reports the result as a Pod condition per mount
(`Attached`, `Busy`, `Released`, or `Failed`). The Workspace reads those
conditions from its Pod watch and reports `Mounting`, `HotMountFailed`, or
`HotUnmountBlocked`. Adding a Worktree does not change the runtime Pod or its
Environment. To remove a mount, the controller marks it for detach; it drops the
entry and its carrier only after `rc-node` reports `Released`, and keeps the
Workspace's holder on the Worktree until then. Unmounting still requires idle
processes: a busy mount reports `HotUnmountBlocked`. Deleting the runtime Pod
removes its bus mounts, so suspend and replacement delete the Pod first and
remove the carriers after it is gone.

A RuntimeDefinition can turn hot mounts off with `storage.hotMount.supported:
false`. Every built-in preset supports them. Without hot mounts, Worktree mounts
fall back to static Pod volumes, and a mount change replaces the runtime Pod.

Retained Workspaces remain running unless stopped or configured with
`spec.idleTimeout` or `spec.maxRunDuration`.
Zero-execution Workspaces can become idle too. The independent retention
controller starts at creation and advances activity on Ready, resume, and the
latest execution completion. Pending and running executions prevent suspension.
At an idle deadline it also asks the runtime supervisor for activity reported
with `rc-kube process touch`, such as tool calls served by a resident agent,
and postpones the suspension when that activity is newer.
Actor executor-use leases also suppress idle suspension during reasoning gaps.
The retention controller resumes only its own automatic idle suspensions;
manual suspension and maximum-run policy take precedence. See
[executor lease coordination](../adr/0013-needy-actors.md#executor-workspaces).

`spec.maxRunDuration` suspends compute that long after a run started,
whatever its activity: the controller stops running executions first.
See [runtime activity and maximum run](../adr/0008-runtime-activity-and-maximum-run.md).

`spec.deleteAfterSuspended` optionally deletes owned storage
after confirmed suspension. It defaults to disabled. The persisted
`status.suspendedAt` starts after compute has stopped, not when a stop was
requested; restarting the controller does not extend the deadline. Legacy
Suspended objects without this timestamp receive a complete grace period.
See [lifetime decisions](../adr/0007-workspace-lifetimes.md).

### Runtime lifecycle actions

A Workspace may define ordered `spec.lifecycle.initialize` and
`spec.lifecycle.beforeStop` actions. Each action contains exactly one of:

- `command`, an exact argv executed without shell interpretation; or
- `script`, source executed by `/bin/sh -ceu`.

An optional `workingDirectory` defaults to `/workspace`. Initialize actions run
as init containers, in order, after all Workspace volumes are mounted and before
the `rc-kube` supervisor starts. They run again for every replacement runtime
Pod and must therefore be idempotent. A failed initialize action prevents the
Workspace from becoming Ready.

Before-stop actions use the runtime container's Kubernetes pre-stop hook. They
run in order during a normal suspension, topology replacement, or deletion, but
remain best effort: Kubernetes continues termination after a failure or when
the Pod termination grace period expires. They do not run after the container
has already exited or during an ungraceful node loss.

Generated Worktrees use the same lifecycle action runner internally. Their PVC
becomes `VolumeReady` as soon as the clone is bound; the Workspace then performs
an idempotent branch checkout in its first init container. The Worktree
controller observes that init container and owns the final Worktree `Ready`
condition. Ordinary independently managed Worktrees retain their bootstrap Job.

### Resident services

`spec.services` lists processes that the `rc-kube` supervisor starts each time
the runtime starts and keeps running, such as an agent that connects out to a
gateway and serves tool calls. A service is not a WorkspaceExec:

```yaml
spec:
  env:
    - name: GATEWAY_URL
      value: wss://gateway.example.com
  services:
    - name: agent
      command: ["device-agent", "serve"]
      env:
        - name: DEVICE_TOKEN
          valueFrom:
            secretKeyRef:
              name: device-token
              key: token
```

- `name` is a DNS label, unique in the list. `command` is an exact argv.
  `workingDirectory` defaults to `spec.defaultWorkingDirectory`, then to
  `/workspace`.
- A service receives the Workspace `env`, which a WorkspaceExec also receives
  by default, overridden by its own `env`. Values may come from a Secret or
  ConfigMap key. A service does not receive credentials or an Agent home.
- `RC_KUBE_SOCKET` holds the local endpoint. `rc-kube process` commands use it
  by default.

The controller passes the list to `rc-kube run --container=rc-kube` as one encoded argument. A
value from a Secret or ConfigMap becomes an `RC_SERVICE_ENV_<n>` variable of the
runtime container, so Kubernetes reads it at container start and the Pod spec
holds only the reference. The supervisor resolves these variables and removes
them from its own environment before it starts any process. Anyone who can
exec into the runtime container can still read them, as with `secretRefs`.

The list, the variables, and the Workspace `env` a service sees are part of the
runtime topology. A change replaces the runtime Pod once no execution is
active, as other topology changes do. A Secret value change takes effect at the
next runtime start. Without services, the topology hash and Pod are unchanged.

The supervisor starts every service once its endpoint listens. It restarts a
service each time it exits, after a delay that starts at 1 second, doubles up
to 1 minute, and starts over after a run of at least 1 minute. On shutdown it
stops services with the same stop grace as other processes and does not
restart them.

Services never count as activity: starting or restarting one does not record
activity, and services do not appear in `status.lifecycle.activeExecutions`.
They do not block idle suspension, maximum-run suspension, topology changes,
or deletion. A service that does real work reports it with
`rc-kube process touch`, as described in
[runtime activity and maximum run](../adr/0008-runtime-activity-and-maximum-run.md).

Each run is a supervisor process record with the ID
`service_<name>_<start time>`. `rcctl ps --id-prefix service_` lists runs, and
`rcctl logs ID` and `rcctl inspect ID` read one. A
Kubernetes object name never contains an underscore, so a run cannot collide
with a WorkspaceExec. The supervisor keeps the five newest finished runs of
each service. Restart notices go to the runtime container log.

Linux and Windows runtimes support services. The Darwin runtime starts the
supervisor from a VM provider hook and does not pass container variables to
it, so the API rejects services on Darwin. `rcctl workspace create` has no
service flags; declare services in the Workspace YAML or through the API.
`rcctl workspace get` lists their names and commands.
See [resident Workspace services](../adr/0009-resident-workspace-services.md).

## WorkspaceExec

WorkspaceExec records a command running in a Workspace or Workspace Environment
draft. `run` creates a Workspace and a WorkspaceExec; `exec WORKSPACE` creates a
WorkspaceExec in an existing Workspace. Both default to non-terminal I/O and
support `-it` and `-d`.

### Desired state

A process records:

- a target Workspace or Workspace Environment draft;
- the exact argv supplied by the caller;
- an optional working directory;
- whether to allocate a PTY;
- process-specific environment and configuration inputs; and
- a one-way desired state from running to stopped.

The Kubernetes object name is the rc process ID. rcctl generates a sortable,
agent-prefixed name such as `codex-01k2...` for a recognized adapter and a
generic `process-...` name otherwise. Commands such as `resume`, `logs`, `stop`,
and `delete` accept a namespace-unique prefix for interactive convenience;
scripts and Kubernetes API clients use the full name. The process spec is
otherwise immutable after creation. Agent-native session IDs are separate and
never substitute for this ID.

The status lifecycle is:

```text
Pending -> Starting -> Running -> Succeeded
                              \-> Failed
                              \-> Stopped
                 runtime loss -> Lost
```

An exit code of zero produces `Succeeded`; another exit code produces `Failed`.
`Stopped` records an explicit stop request. `Lost` means the original process
no longer exists because its runtime disappeared. Terminal states never return
to Running. Terminal status retains the exit code when available, completion
time, termination reason, and the persistent transcript index.

### Start sequence and at-most-once execution

Process creation is declarative:

1. `rcctl` creates the WorkspaceExec object and immediately prints its ID.
2. `rc-controller` resolves a ready target runtime.
3. The controller invokes `rc-kube process start <id>` through Pod exec.
4. `rc-kube` uses the WorkspaceExec UID as its idempotency key and starts the
   command at most once.
5. The controller records Running after the supervisor acknowledges ownership.
6. `rcctl` attaches after Running is observed.

The client never starts an unmanaged process and then backfills a CR. A
controller retry with the same UID returns the existing process. A runtime Pod
restart does not repeat a command whose effects may already have occurred.

### Commands and agent adapters

The command argv is executed exactly as supplied. Adapters do not insert,
remove, reorder, or reinterpret command arguments.

An adapter for a recognized coding agent may supply default environment,
credential paths, status detection, and Agent home layout. An unrecognized
command still runs, but rcctl warns and does not automatically select an
AgentCredential. A caller explicitly selects generic Credentials with repeated
`--credential <name>` flags. There is no flag that implicitly exposes every
Credential. Credentials use `/run/rc/credentials/<name>/`, and
`RC_CREDENTIALS_DIR` points to `/run/rc/credentials`. A Process Credential may
independently configure raw Secret-backed `files` and non-secret literal
`envs`; selecting it applies both sets of projections. An SSH Private Key
Credential may carry a native OpenSSH configuration fragment. rc replaces its
`${identityFile}` and `${knownHostsFile}` placeholders with temporary
credential paths, exposes the rendered fragment through
`~/.ssh/config.d/rc-<credential>.conf`, and idempotently adds the corresponding
`Include` to `~/.ssh/config`. OpenSSH remains responsible for interpreting all
other directives.

### Terminal and attach behavior

`run` and `exec` default to non-terminal I/O. `-t` allocates a PTY and
`-i` forwards stdin; use `-it` for an interactive terminal. A
PTY process supports bracketed input, resize, signals, and an unmodified
terminal byte stream; client disconnect leaves the PTY and process owned by
`rc-kube`.

Multiple clients may attach read-write to one process. The supervisor
serializes their input. The client that most recently produces keyboard,
mouse, paste, or focus interaction becomes foreground and determines the
shared PTY size. `rc-kube` appends bytes read from the PTY master to the bounded
transcript and broadcasts those exact same bytes to attached clients without
parsing or rendering them. Attach first replays that raw transcript and then
follows live output without a gap. The attach request carries the client's
initial size so registration and the first PTY resize happen atomically before
its input is forwarded. Each attach has a stable client ID and remembered
viewport. Because one PTY has one size, background clients do not receive an
independently rendered viewport. Slow clients are explicitly disconnected
instead of silently losing output.

`rcctl attach <id>` means reconnect to that rc-managed live process. It
does not refer to a Codex or other agent-native session ID. If the process or
runtime no longer exists, resume fails; it neither creates another process nor
invokes an agent-native resume command.

### Stop and logs

`rcctl stop <id>` changes the one-way desired state. The supervisor sends
SIGTERM to the process group, waits for the configured grace period, and then
uses SIGKILL. Stopped processes cannot be started again. Deleting the CR is a
separate operation.

Terminal output is appended to the target persistent volume and is not stored
in CR status. It may contain source code, command output, and secrets printed by
the process, so the Workspace volume is sensitive data. Log storage has a
configurable bound and reports truncation. The append-only raw transcript is
also used to seed a newly attached terminal and survives process exit and
runtime restarts. When the target runtime exists, `logs` reads through
`rc-kube`. Otherwise the controller creates a short-lived read-only helper Pod
that mounts only the target log volume. The helper does not mount Worktrees or
Credentials and does not change the target desired state.

## Credentials and Agent homes

A Workspace is one trust boundary. Processes running as the same user can
inspect each other's files and process environment, so process-level Credential
selection is a convenience and compatibility feature rather than strong
isolation. Tasks that do not trust each other use different Workspaces.

Workspace AgentCredential references are ordered:

- one compatible AgentCredential is selected automatically;
- with several compatible references, the first is the default; and
- a process may select another reference explicitly.

The selected default is exposed at the adapter-native path. Alternate
credentials use their own Agent homes; for Codex, the adapter points each
process at the corresponding separate `CODEX_HOME`.

Agent home state is scoped by Workspace, Agent Type, and Agent Credential. All
matching processes share configuration, caches, and agent-native session
metadata, for example under
`/home/agent/.rc/agents/codex/<credential-name>/`. Secret files such as Codex
authentication are projected through a temporary runtime path and linked or
otherwise exposed inside the Agent home; they are never copied into the
persistent home PVC. A restarted runtime receives a fresh Secret projection
while retaining the non-secret Agent home.

SSH configuration follows the same lifetime split. The non-secret managed
`Include` in `~/.ssh/config` persists, while rendered SSH Configuration
Fragments, identity files, and known-host files exist only while at least one
process uses their Credential. Existing user SSH configuration is
preserved. Fragment names are derived from Credential names and load in lexical
order.

Environment edit operations do not permanently associate Credentials with an
Environment. A process targeting an Environment draft may request a Credential
for that operation, but commit does not copy the credential projection. A
command that deliberately copies a token into `/home/agent` is user-controlled
behavior; rc does not scan committed files for secrets.

## Environment pass-through

Commands inherit the environment of the calling `rcctl` process by default.
`--no-env-passthrough` disables this behavior. `--env NAME`, `--env NAME=value`,
and `--env-file` provide selective input and explicit overrides.

Automatic pass-through excludes values that describe the caller's local paths,
terminal, Kubernetes client, shell integration, IDE session, or runtime.
This includes well-known names and families such as:

```text
PATH
HOME
PWD
OLDPWD
USER
LOGNAME
SHELL
SHLVL
_
KUBECONFIG
KUBERNETES_*
XDG_RUNTIME_DIR
XDG_*
SSH_AUTH_SOCK
TMP
TEMP
TMPDIR
TERM
COLORTERM
TERM_*
LINES
COLUMNS
ATUIN_*
CLAUDE_CODE_*
CODEX_*
GEMINI_CLI_IDE_*
GHOSTTY_*
HOMEBREW_*
MISE_*
NIX_*
STARSHIP_*
SWIFTLY_*
VSCODE_*
VOLTA_*
XPC_*
__*
RC_*
```

Names that conventionally point at host filesystem locations are also
excluded, including names ending in `_PATH`, `_DIR`, `_HOME`, `_ROOT`,
`_PREFIX`, `_FILE`, or `_SOCK`, plus conventional path variables such as
`FPATH`, `GOPATH`, `MANPATH`, `PYTHONPATH`, and `PYTHONSTARTUP`. Host runtime
hooks such as `GIT_ASKPASS` and `NODE_OPTIONS` are excluded for the same
reason.

These names are not protected. An explicit `--env` may add any of them back.
The effective precedence is target runtime defaults, Workspace configuration,
automatic caller pass-through, env files, and explicit env flags. Agent
adapters only fill values that remain unset. rcctl warns if an override is
likely to break a recognized adapter, but it does not reject the value. rc
process identity and supervisor control never depend on environment variables
that a caller can override.

Passed values are stored in a temporary Secret owned by the WorkspaceExec rather
than inline in the CR. The controller reads that Secret only when starting the
process and deletes it once the execution is Running or terminal; a started
execution is never started again. A referenced Secret that the WorkspaceExec
does not control is left in place. The OwnerReference still removes a Secret
whose execution never started.

## Kubernetes access from a Workspace

A Workspace is Kubernetes-enabled by default but is not a Linux privileged Pod.
The controller ensures one shared `rc-workspace` Service Account and supporting
Role/RoleBinding in each namespace that needs it.

The default Role can manage, in its namespace:

- all rc custom resources;
- Secrets and ConfigMaps required by Credential import and Workspace
  configuration; and
- Pod exec, logs, and port-forward needed to start, attach to, inspect, and
  reach child runtimes.

It does not grant general management of Deployments, StatefulSets,
RoleBindings, or other unrelated Kubernetes resources.

Workspace creation supports three direct choices:

```text
default                         use the namespace rc-workspace Service Account
--no-service-account            disable Service Account token mounting
--service-account <name>        use that same-namespace Service Account
```

Selecting a Service Account does not add a custom grant layer or an rc-specific
impersonation check. Cluster administrators are responsible for the permissions
available to callers and selected accounts. A more privileged account allows
the Workspace agent to use ordinary Kubernetes and rcctl operations beyond the
default rc Role.

Linux Workspace runtime Pods set `enableServiceLinks: false`. Thus, the
kubelet does not add the other Services of the namespace to the process
environment. The kubelet always adds the `KUBERNETES_*` variables for the API
server. When the Workspace sets `automountServiceAccountToken: false`, the
controller starts rc-kube with `--hide-kubernetes-environment`. rc-kube then
removes all `KUBERNETES_*` variables from its own environment before it starts
a process. This applies to services, executions, terminals, and lifecycle
actions. A `KUBERNETES_*` variable in `spec.env` stays, because it does not
come from the container environment. When the token is mounted, the variables
stay and in-cluster clients work. A `kubectl exec` into the runtime container
does not go through rc-kube, so it still sees the variables.

These two changes have no field in the plan fingerprint. An upgrade does not
replace a running runtime Pod. The new behavior starts with the next runtime
Pod, for example after a suspend and start or a topology change.

Inside a Pod, rcctl discovers its namespace from the mounted Service Account
namespace file. Outside the cluster, namespace selection follows kubectl:
explicit `--namespace` or `-n`, then the kubeconfig context namespace, then
`default`.

## CLI target resolution

An XDG configuration file may select a default Workspace and Environment per
Kubernetes context and namespace. `exec WORKSPACE` explicitly selects an
existing Ready Workspace. `run` always creates an independent Workspace and
may use the configured default Environment.

Environment, Repository, and Worktree arguments with `exec` are requirements:
`--environment` must match and each code resource must already have a matching
mount. A missing Workspace or mismatched requirement is an error.

A new Workspace uses command options and caller environment pass-through.
Creation flags (`--name`, `--image`, `--storage-class`, `--size`,
`--service-account`, `--rm`, `--retain`) are exposed only by `run`. It never copies a default
Workspace's live home, mounts, credentials, or resource settings. A known agent
may select the sole compatible AgentCredential in the namespace; several
candidates require explicit `--agent-credential` flags.

Referenced Environments, Repositories, and existing Worktrees must already be
Ready. `run --repo NAME` creates and mounts a generated Worktree from the
Repository; `--worktree NAME` mounts an existing Worktree. Generated Worktrees
are owned by the new Workspace, including retained Workspaces.

Unnamed `run` defaults to `DeleteAfterProcessesExit`; `run --rm` makes that
intent explicit for either named or unnamed targets. `run --retain` sets
`Retain`. Named runs retain by default, with no deprecation warning. Explicit `--rm=false` also preserves the previous retained behavior.
The CLI prints the effective policy on stderr before starting execution. Once
the WorkspaceExec exists, the retention
controller handles cleanup even if the client disconnects. It waits five
minutes after all processes become terminal so clients can read results and
logs, or fifteen minutes after creation if no WorkspaceExec was created.
Before execution creation succeeds, rcctl cleans up a temporary Workspace on
preparation failure. Existing Worktrees are never owned or deleted by this
cleanup.

## CLI surface

The initial Workspace and process commands are expected to include:

```text
rcctl repo clone <url> [--with-submodules] [--recursive-submodules]
rcctl repo list [-o table|wide|json|yaml]
rcctl repo get <name> [-o table|json|yaml]
rcctl repo delete <name>

rcctl worktree list [-o table|wide|json|yaml]
rcctl worktree get <name> [-o table|json|yaml]
rcctl worktree exec <name> -- <command> [args...]
rcctl worktree delete <name>
rcctl worktree detach <name> --workspace <owner>
rcctl worktree adopt <name> --workspace <owner>

rcctl workspace create <name>
rcctl workspace list [-o table|wide|json|yaml]
rcctl workspace get <name> [-o table|json|yaml]
rcctl workspace mount repo <repository> [mount options]
rcctl workspace mount worktree <repository>/<worktree> [mount options]
rcctl workspace unmount <workspace> <mount> [--force] [--no-wait]
rcctl workspace start <name>
rcctl workspace stop <name> [--force]
rcctl workspace delete <name> [--force]
rcctl workspace port-forward <name> <local-port>[:<remote-port>]

rcctl run [options] [--rm | --retain] [--name <name>] [-it] [-d] -- <command> [args...]
rcctl exec [options] [-it] [-d] <workspace> -- <command> [args...]
rcctl attach <id>
rcctl ps [-a] [--workspace <name>] [--all-namespaces] [-o table|wide|json|yaml]  # aggregates each running supervisor
rcctl inspect <id> [-o table|json|yaml]
rcctl logs <id>
rcctl stop <id>
rcctl rm <id>
rcctl cp <src> <workspace>:<path> | rcctl cp <workspace>:<path> <dst>
```

Standard input follows a pipe. Without `-i` (`spec.stdin` false) a non-TTY
command reads end of file at once. With `-i`, the attach bridge sends input as
length-prefixed frames on the attach connection and ends them with a zero-length
frame. The supervisor writes every byte to the command and then closes its
input, while the same connection keeps streaming output. Carrying the end
in-band keeps its order with the data and works on Windows named pipes, which
support half-close only in message mode. A connection that drops before the end
frame ends the attach without closing the input. A
foreground `run` or `exec` attaches losslessly: the supervisor applies
backpressure to that client instead of disconnecting it, so the command waits
for a slow reader. Other clients, such as `rcctl attach`, are still dropped
when they fall behind. A replay is limited to the transcript: when output
before the attach exceeded it, the attach and `logs` responses report
`transcriptTruncated`, the replay stops at the limit without a notice in the
output, and rcctl exits with an error. Bridge errors go to standard error. A
live `logs` read is final; the offline reader serves only a runtime that is
gone, so output is never repeated.

`cp` streams a tar archive through `rc-kube copy-from` and `rc-kube copy-to` over
Pod exec, so it needs no tar in the runner image, bypasses process transcripts,
and has no size limit. A relative remote path starts at the Workspace directory.
An existing destination directory receives the source inside it; otherwise the
copy takes the destination name. Unpacking goes through `os.Root`, so archive
entries and links cannot write outside the destination's parent.

Repository clone does not initialize submodules by default.
`--with-submodules` initializes direct submodules;
`--recursive-submodules` initializes nested submodules and implies
`--with-submodules`. These map to an optional `spec.submodules` object whose
`recursive` field controls traversal depth.
A submodule that cannot be updated leaves the Repository not ready by default.
`--continue-on-submodule-failure` sets `spec.submodules.failurePolicy` to
`Continue`, which keeps the parent checkout ready and reports each failed path
on the `SubmodulesReady` condition.
`repo delete` (also available as `repo remove` and `repo rm`) deletes the
Repository resource; Kubernetes garbage collection deletes its owned parent
PVC and bootstrap Jobs.

`workspace mount repo` creates and mounts a writable Worktree by default. Its
explicit `--read-only` form mounts the Repository parent itself. Topology
changes follow the active-process rejection and `--force` rules above. Mount
options include `--workspace`, `--path`, `--name`, `--access-mode`, `--force`,
and `--no-wait`.
For a generated Worktree, `--access-mode` overrides the child PVC access modes
and may be repeated or comma-separated. For example, an iSCSI StorageClass that
supports a mounted filesystem on only one node can use:

```sh
rcctl -n default workspace mount repo rc \
  --workspace rc-dev \
  --name rc \
  --path rc \
  --access-mode ReadWriteOnce
```

When `--access-mode` is omitted, generated Worktrees inherit the actual source
PVC access modes (normally `ReadWriteOnce`). Explicit `ReadWriteMany` remains
available for a driver that supports it. See [clone storage planning](worktree-storage.md).
Mount and unmount validate the requested topology before stopping processes,
then wait for `status.observedGeneration` and the Ready condition to observe
the updated generation unless `--no-wait` is set. An explicitly selected
Worktree must already be Ready and have a child PVC. rcctl takes no
reservation: the Workspace controller admits each mount by compare-and-swap on
the Worktree's hold set (`repositories.rc.ayaka.io/holders`), where a writable
mount is an exclusive `write` holder. A conflicting writer is reported
asynchronously as Ready=False with reason `WorktreeInUse` and a message naming
the holder; rcctl prints that message and stops waiting, and the mount starts
once the other writer releases the Worktree. A running runtime is not stopped
for a conflict on a Worktree it does not yet use. A failed process stop rolls
the topology intent back. The writable Worktree generated by `workspace mount repo` uses an ordinary
bootstrap Job and reaches Ready before the existing runtime is stopped;
Temporary Workspaces may still use deferred in-runtime checkout because they do
not disrupt an existing machine.

`worktree exec` creates a `WorktreeExec` and runs the exact argv in a Job that
mounts the Worktree child PVC directly. It is an exclusive `write` holder on the
Worktree, like a Workspace with a writable mount. This is intentionally a narrow, lightweight
operation for short commands that need only the base Runner Image: it does not
create a Workspace home PVC or provide Environment state, caches, credentials,
process persistence, or a terminal. Commands needing those capabilities use
`run --rm --worktree`. RepositoryExec and WorktreeExec record the
Job name in status before attempting Job creation. A recorded Job that later
disappears terminates as `JobLost`; the controller never recreates it, avoiding
the risk of repeating a side effect. While a WorktreeExec Job is non-terminal,
every observation also restores its missing holder or stops the Job if another
writer holds the Worktree or the holder cannot be verified. `worktree delete` (also
`remove` and `rm`) refuses while a Workspace spec mounts the Worktree, then
deletes it. The controller closes the hold set, waits for admitted holders and
Pods (published as `DeletionBlocked`), and only then finalizes; deleting the CR
then garbage-collects its owned PVC and bootstrap Job.

For `run`, the first positional argument is the command. For `exec`, the
Workspace name precedes the command; for `env exec`, the Environment name
precedes it. rcctl flags must precede that first positional argument. The
optional `--` separator before the command is stripped; all remaining command
arguments are preserved exactly, including flags intended for the child.

`run` and `exec` default to non-terminal I/O, wait for completion, and return
the command's exit code. `-it` attaches an interactive terminal and `-d` returns
after startup. Both create a WorkspaceExec and allow concurrent processes.

`ps` lists running processes across the current namespace. `-a` also includes
pending and completed executions. `--workspace` selects only processes whose
target kind is Workspace and whose target name matches; Environment drafts
with the same name are excluded. `--phase` explicitly selects a phase,
including terminal phases without requiring `-a`. Agent type, ID prefix and
all-namespace filters remain available.

The compact table contains ID, Workspace (or `env/NAME` for Environment drafts),
command, status and age. `-o wide` adds agent type, TTY, client count and exit
code. Records are ordered oldest first. `-o json` and `-o yaml` preserve full
resource data. `inspect ID` provides details; `attach`, `logs`, `stop`, and `rm`
operate directly on the process ID. `rm` requires a terminal process.

`workspace port-forward` uses Kubernetes Pod port-forward and does not require
a declared container port. Closing the client stops only the forwarding
connection. Long-lived exposure remains an explicit Service or Ingress managed
outside this feature.

## Retention and deletion

Finishing a process does not delete a retained Workspace, home volume,
WorkspaceExec record, transcript, or automatically created Worktree. A Workspace
with an idle timeout may suspend to release compute while retaining its state.
The opt-in `spec.deleteAfterSuspended` stage then deletes the
Workspace and owned storage after the configured recovery interval. No snapshot
is taken automatically. `Retain` disables command-completion cleanup, but does
not override an explicit lifecycle policy.

A Workspace with `DeleteAfterProcessesExit`, as created by an unnamed `run`
or `run --rm`, is deleted after the terminal grace period, independently of the
CLI connection; this command lifetime takes precedence over idle stages.
The optional `spec.idleTimeout`, `spec.maxRunDuration`, and
`spec.deleteAfterSuspended` clocks all remain disabled when omitted or zero.
`run` and `workspace create` expose `--idle-timeout`, `--max-run-duration`, and
`--delete-after-suspended` directly; Environments do not provide lifecycle
defaults. CLI and direct API creation use the same fields.

Automatic deletion first closes a persistent execution admission fence on the
Workspace, then scans active executions. Before every runtime start the
WorkspaceExec controller reads that Workspace without the cache and starts
nothing when the fence is closed; it writes nothing to the Workspace. An
execution persisted before that read appears in the scan, and DELETE keeps
the closed fence's resourceVersion. ProcessClient rejects fenced
or deleting owners early; direct API submissions are checked by the controller
and fail with `WorkspaceAdmissionRejected` if closure won. Ownership references
pin resource identity and cleanup but do not grant execution admission. See the
[concurrency proof and alternatives](../adr/0007-workspace-lifetimes.md#execution-admission-and-automatic-deletion).

Deleting a Workspace:

- terminates its active processes;
- deletes its runtime Pod, home volume, process records, and transcripts; and
- deletes generated Worktrees owned by the Workspace, while retaining
  independent Worktrees selected with `--worktree`.

The CLI rejects deletion with active processes unless `--force` is present.
Direct Kubernetes deletion is treated as an explicit forced deletion and uses
a finalizer to ask the supervisor to terminate processes before storage
cleanup.

Both `run --repo` and `workspace mount repo` create Workspace-owned Worktrees
that cascade by default. `--cascade-created-worktrees` is a deprecated compatibility
flag: it reports the default behavior and never deletes label-only legacy resources.
Independent Worktrees are retained. The CLI prints which Worktrees will cascade
or remain, and rejects deletion if another live Workspace mounts an owned Worktree.

Use `rcctl worktree detach NAME --workspace OWNER` before owner deletion to keep a
Ready checkout independently. Use `rcctl worktree adopt NAME --workspace OWNER`
to explicitly migrate a reviewed independent or legacy checkout to Workspace
ownership. `worktree get` shows ownership separately from the generated-for hint.
No resources are automatically adopted based on labels or reused Workspace names.

Runtime creation reserves every Worktree mount, including read-only mounts, on
the Worktree with an optimistic metadata patch. Cleanup closes that same gate
and waits for admitted consumers before releasing storage protection. Direct
Workspace API writes cannot grant runtime access to a deleting Worktree. Direct
PVC deletion follows the same fence and cleanup path; after storage disappears,
the live Worktree reports `VolumeClaimLost` and never silently reclones data.

See [the ownership decision](../adr/0006-workspace-worktree-ownership.md) for
foreground GC ordering, the admission protocol, shared mounts, and migration details.

The shared namespace `rc-workspace` Service Account and RoleBinding outlive
individual Workspaces.

## Proposed API shapes

These examples communicate ownership and intent. They are not generated CRDs
and do not settle exact field names.

```yaml
apiVersion: workspaces.rc.ayaka.io/v1alpha1
kind: WorkspaceEnvironment
metadata:
  name: rust-node
spec:
  image: ghcr.io/example/rc/runner:latest
  storage:
    storageClassName: clone-capable
    size: 20Gi
  editorIdleTimeout: 10m
status:
  currentRevision: 3
  currentVolumeClaimName: rust-node-current-3
  draftVolumeClaimName: rust-node-draft
  editorPodName: rust-node-editor
  conditions: []
```

```yaml
apiVersion: workspaces.rc.ayaka.io/v1alpha1
kind: Workspace
metadata:
  name: rc-dev
spec:
  desiredState: Running
  environments:
    - name: rust-node
  mounts:
    - name: rc
      path: rc
      worktreeRef:
        name: rc-main
    - name: docs-source
      path: docs-source
      repositoryRef:
        name: docs
      readOnly: true
  agentCredentialRefs:
    - name: codex-personal
    - name: codex-team
  credentialRefs:
    - name: github
  serviceAccountName: rc-workspace
  automountServiceAccountToken: true
  resources: {}
status:
  environments:
    - name: rust-node
      revision: 3
      image: ghcr.io/example/rc/runner:latest
      volumeClaimName: rc-dev
      materialization: Clone
  runtimeImage: ghcr.io/example/rc/runner:latest
  homeVolumeClaimName: rc-dev
  podName: rc-dev
  conditions: []
```

```yaml
apiVersion: workspaces.rc.ayaka.io/v1alpha1
kind: WorkspaceExec
metadata:
  name: codex-01k2example
spec:
  targetRef:
    kind: Workspace
    name: rc-dev
  command:
    - codex
    - implement the task
  workingDirectory: /workspace/rc
  tty: true
  desiredState: Running
status:
  phase: Running
  runtimePodUID: example
  startedAt: "2026-08-20T10:00:00Z"
  attachedClients: 2
  conditions: []
```

An Environment draft target uses `kind: WorkspaceEnvironment` plus an explicit
draft selector in the final API. The scaffold implementation should choose a
union shape that can be validated with CEL without treating the draft as a
separate Kubernetes Kind.

## Implementation stages

### 1. Scaffold the APIs

Use Kubebuilder rather than manually creating API or controller files:

```sh
kubebuilder create api --group workspaces --version v1alpha1 --kind WorkspaceEnvironment
kubebuilder create api --group workspaces --version v1alpha1 --kind Workspace
kubebuilder create api --group workspaces --version v1alpha1 --kind WorkspaceExec
```

Define reference, storage, mount, target, phase, and condition types. Add CEL
validation for immutable process execution fields, mount union fields,
same-object target variants, and one-way stop behavior where schema validation
can express it. Mark WorkspaceEnvironment with plural `workspaceenvironments`
and short name `env`. Regenerate manifests and DeepCopy methods after type
changes.

### 2. Build Environment storage and editing

Implement current/draft PVC reconciliation, revision status, editor Pod
creation, idle suspension, and commit coordination. Start with non-interactive
draft commands before the complete terminal client. Verify that the configured
StorageClass supports PVC clone behavior in envtest where possible and in an
isolated Kind end-to-end cluster with a clone-capable CSI driver.

### 3. Build Workspace storage and lifecycle

Implement optional Environment cloning, blank home volumes, runtime Pod
creation, Running/Suspended state, code mount validation, Worktree write
exclusivity, and topology replacement rules. Add the namespace Service Account,
Role, and RoleBinding reconciler. Keep credential material out of the home
volume from the first implementation.

### 4. Build the rc-kube supervisor

Add an `rc-kube` entry point and a versioned local protocol. Implement
idempotent start by WorkspaceExec UID, process groups, PTY and non-PTY I/O,
signals, exit observation, bounded transcript persistence, and Unix-socket
attach. The base Workspace image must contain a compatible `rcctl` binary. On
Linux the controller injects `rc-kube`; Windows and Darwin images contain it.

### 5. Reconcile processes

Implement controller-to-supervisor Pod exec, status transitions, at-most-once
retries, stop escalation, runtime-loss detection, and Environment draft
targets. A controller restart must find the existing UID-owned supervisor
process rather than create a second process.

### 6. Add rcctl workflows

Add Environment, Workspace, and Agent commands; XDG default Workspace
and Environment selection; namespace resolution; explicit Temporary Workspace creation;
exact target validation; ordered Credential selection; caller env pass-through;
and temporary Secret cleanup. Treat the first positional argument as the
command, with optional `--` disambiguation, and preserve the remaining argv
exactly.

### 7. Complete terminal and log access

Add multiple attached clients, foreground resize arbitration, raw PTY stream
broadcast, reconnect, list metadata, transcript reads, and the suspended-target
helper Pod. Add Workspace port-forward after runtime Pod discovery is stable.

### 8. Add cleanup and end-to-end coverage

Implement finalizers, forced stop, generated-resource labels, explicit cascade
cleanup, and retention tests. End-to-end tests must use a dedicated Kind
cluster and cover PVC clone requirements, disconnect and reattach, concurrent
processes, runtime loss, Worktree write exclusion, nested rcctl dispatch, and
Service Account opt-out.

After Go changes, run `make lint-fix` and `make test`. After API or marker
changes, run `make manifests` and `make generate` as required by the repository
guide.

## Deferred implementation choices

The accepted design does not yet select:

- exact CRD field nesting, status reason strings, and print columns;
- image repository names and release coupling between rc-controller and
  rc-kube;
- the default transcript byte limit and process stop grace period; or
- controller polling and runtime health-check intervals.

These choices can be made while implementing their owning stage without
changing the resource and lifecycle contract above.

The implementation uses a versioned, line-delimited JSON handshake for local
`rc-kube` control requests and a raw byte stream after attach acknowledgement.
Durable transcripts remain bounded append-only byte logs rather than terminal
events; rc does not emulate or re-render the child terminal.
