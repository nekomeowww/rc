# Research: Pod Manifest and rc-kube Modules

Date: 2026-12-25. Read-only research. No repository code was changed.

## Question

The manager decides, per workload, which Features are on and in which mode
(`internal/objects/configs/runtimedefinition/features.go`, `decideFeatures`;
ADR 0016). Inside the Pod, `rc-kube` has no notion of a Feature:

- The subcommand selects the part: `serve`, `serve-device`, `docker-lazy`.
- Flags switch parts on: the Data Plane runs when any listen flag is set
  (`cmd/rc-kube/serve_dataplane.go`, `dataPlaneOptions.enabled`).
- Probing switches parts on: `docker-lazy` calls
  `cdidindnvidia.EnsureSpec("/", ...)`, which writes a CDI spec only when
  `/dev/nvidia[0-9]*` exists. A failure is printed to stderr and ignored
  (`cmd/rc-kube/docker_lazy.go`, near line 266).

Nothing reports which in-Pod parts run, which are unavailable, or which
failed. A workload whose Feature decision says "GPU, mode HostDevice" but whose
Pod has no device nodes runs without a GPU and says nothing. ADR 0016 rejects
exactly this ("a Workspace that silently runs with less than it asked for fails
later, inside the Workspace, where the cause is hard to see").

Proposed direction: a **Pod Manifest** (typed document, rendered by the
manager from the decided Features, handed to `rc-kube`) plus **Modules** in
`rc-kube` (name, requires, Probe, Start, Ready, Stop; states; an lsmod-like
listing). Constraint: minimal Kubernetes API calls.

## 1. containerd plugin registry

Sources:

- Registration, Graph, ErrSkipPlugin:
  https://github.com/containerd/plugin/blob/eaf7e69731c35651611d5d24dc28638e24ce4d3f/plugin.go (tag v1.1.0)
- InitContext, Meta, Set, GetSingle/GetByID:
  https://github.com/containerd/plugin/blob/eaf7e69731c35651611d5d24dc28638e24ce4d3f/context.go
- Loader (required plugins, skip vs fail):
  https://github.com/containerd/containerd/blob/b4360bae32f7d0571150dab8258809695f684834/cmd/containerd/server/server.go#L255-L356 (tag v2.2.1)
- Introspection (status reported to `ctr plugins ls`):
  https://github.com/containerd/containerd/blob/b4360bae32f7d0571150dab8258809695f684834/plugins/services/introspection/local.go#L215-L260
- `ctr plugins ls` STATUS column (`ok`, `skip`, `error`):
  https://github.com/containerd/containerd/blob/b4360bae32f7d0571150dab8258809695f684834/cmd/ctr/commands/plugins/plugins.go#L120-L135

How it works:

- `Registration{Type, ID, Config, Requires []Type, InitFn func(*InitContext) (any, error)}`.
  `Registry.Graph(filter)` does a depth-first topological sort over
  `Requires`, panics on a cycle, and drops entries the `DisableFilter`
  matches (config `disabled_plugins`).
- `Requires` names **Types**, not IDs, and `"*"` means "everything". A
  missing dependency is not an error at graph time. It shows up only when
  `InitFn` calls `ic.GetSingle(t)` / `GetByID` and gets `ErrPluginNotFound`.
- `InitFn` returning an error wrapping `ErrSkipPlugin` means "configured or
  environment says do not load". The comment on `ErrSkipPlugin` says it lets the
  loader "differentiate between a plugin which is configured not to load and
  one that fails to load". The loader logs `skip loading plugin` at Info and
  `failed to load plugin` at Warn, then **continues in both cases**.
- Only IDs listed in config `required_plugins` make a failure fatal
  (`load required plugin %s`). A required plugin that is never registered is
  also fatal (`required plugin %s not included`).
- `RegisterReadiness()`: a plugin that registers a readiness waiter during init
  may no longer fail (`plugin failed after registering readiness`).
- Each initialized plugin keeps `Meta{Exports, Capabilities, Platforms}` and
  its `err`. Introspection turns the error into a gRPC `Status`. `ctr plugins ls`
  prints `ok`, `skip` (when the error is `ErrSkipPlugin`), or `error`.
- Optional behaviors are discovered by type assertion on the returned
  instance (`instance.(grpcService)`, ttrpc, TCP services in `server.go`).

Copy:

- Three outcomes that are different on purpose: loaded, skipped (not
  applicable here), failed. Keep the reason (error) on the record, not only in
  the log.
- Fatality is a property of the **deployment**, not of the plugin: the same
  plugin is optional on one host and required on another
  (`required_plugins`). For rc, the Pod Manifest says which modules are
  required for this workload.
- One status listing that prints every registered entry, including the
  ones that did not load (`ctr plugins ls`).
- Optional capabilities by type assertion on the instance.

Avoid / pitfalls:

- Silent degradation is the default. Without `required_plugins`, a failed
  plugin is one Warn line among hundreds at startup, and dependents fail
  later with "not found", far from the cause. Operators commonly see "failed
  to load plugin" warnings for snapshotters that do not apply to their host
  (btrfs, zfs, devmapper) and learn to ignore the warnings. Mixing "does not
  apply here" with "broken" in one log stream trains people to ignore both.
- Dependencies by Type with late lookup. rc has a small, closed set of
  modules. Use names and validate the whole graph (unknown names, cycles) when
  the host is built, so a mistake fails in a unit test, not at runtime.
- `InitFn` both constructs and starts the plugin. You cannot ask "would this
  load?" without loading it. rc wants Probe separate from Start.

## 2. systemd `Condition*=` / `Assert*=`

Source: https://github.com/systemd/systemd/blob/v257/man/systemd.unit.xml
(sections "Conditions and Asserts", `Requires=`, `ConditionCapability=`,
`ConditionControlGroupController=`, `ConditionVirtualization=`,
`ConditionPathExists=`). Tagged release v257.

Semantics (quoted from the man page source):

- Conditions: "the starting of the unit will be (mostly silently) skipped".
  Asserts: "aborted with an error message". "Failing conditions or asserts
  will not result in the unit being moved into the `failed` state."
- Checks run "at the time the queued start job is to be executed", after
  ordered predecessors finished, so they "can validate system state after
  the units ordered before completed initialization".
- Several conditions are ANDed. `Condition…=|…` makes a "triggering" (OR)
  condition. `!` negates.
- "Units with unmet conditions are considered to be in a clean state and will
  be garbage collected ... the condition failure may or may not show up in the
  state of the unit."
- `Requires=` does not propagate a skip: "failing condition checks ... do not
  cause the start job of a unit with a `Requires=` dependency on it to fail".
- `ConditionCapability=` checks the **bounding set** of the service manager,
  "this does not check whether capability is actually available in the
  permitted or effective sets".
- `systemd-analyze condition` evaluates expressions without starting a unit.

Copy:

- Two kinds of host checks with different meaning: "does not apply here"
  (skip, clean, not an error) and "must hold, or this is broken" (assert,
  error). rc maps this onto the module's `required` bit from the manifest: the
  same Probe result is `Unavailable` (reported) for an optional module and a
  fatal failure for a required one.
- Probes evaluated just before Start, after dependencies are Ready, so a
  probe can see state that a predecessor created (for example the CDI spec a
  GPU module wrote before Docker starts).
- A dry-run command (`systemd-analyze condition`) maps to
  `rc-kube modules --probe` that runs probes and prints the result without
  starting anything.

Avoid / pitfalls:

- Skips that disappear from status (garbage collected units). rc must keep
  `Unavailable` modules in the listing with the reason.
- Skips that do not propagate to dependents. In rc, a module whose dependency
  is `Unavailable` or `Failed` must itself be `Unavailable` with reason
  `DependencyUnavailable: docker requires gpu-cdi`.
- Checking the wrong capability set. For "can this process do X", read
  `CapEff` (effective), not `CapBnd`.

## 3. s6-rc and runit

Sources (skarnet pages have no versions; retrieved 2026-12-25):

- s6 readiness notification: https://skarnet.org/software/s6/notifywhenup.html
- s6-rc service definitions: https://skarnet.org/software/s6-rc/s6-rc-compile.html
- s6-rc transitions: https://skarnet.org/software/s6-rc/s6-rc.html
- runit `sv`: https://manpages.debian.org/bookworm/runit/sv.8.en.html (Debian bookworm package page)

How it works:

- s6: a daemon writes a newline to the fd number named in `notification-fd`
  when it is ready, then closes the fd. The supervisor records readiness in
  `supervise/status` and broadcasts a `U` event. Polling
  (`s6-notifyoncheck`) is a fallback that "works, but is suboptimal". Without
  daemon support "it's impossible to provide reliable startup notifications".
- s6-rc: service types oneshot, longrun, bundle. `dependencies.d` lists
  direct dependencies, and all of them are hard. "A service starts as soon as
  all its dependencies are ready, but never earlier." "If a transition fails,
  s6-rc will not perform the transitions that depend on it", independent
  transitions continue, and the exit status is 1. `timeout-up` turns a slow
  start into a failure. `s6-rc -a list` / `-da list` print up and down
  services.
- runit: no dependency graph. The pattern is to call `sv start <dep>` (or
  `sv check`) at the top of a `run` script and exit when it fails, so runsv
  retries. `./check` exiting 0 means "up". `sv -w` sets the wait timeout
  (default 7 s).

Copy:

- Readiness is a separate signal from "process started", and the module
  pushes it (s6), not the host polling it. In Go: `Start` returns, and the
  module closes a channel or returns from `Ready(ctx)` when it serves.
- Dependents start after dependencies are **Ready**, not after they are
  started. Failure blocks only the dependent subtree; independent modules
  continue (s6-rc). This is what rc needs: a broken GPU module must not stop
  the Data Plane.
- A start timeout per module that turns a hang into a `Failed` with reason
  `StartTimeout`.

Avoid / pitfalls:

- runit-style "retry until the dependency is up" hides a permanent failure
  as an endless restart loop. In rc, the kubelet already restarts containers;
  rc-kube must not add its own retry loop for required modules.
- Polling readiness at a fixed interval adds latency and races (s6 notes the
  race on the plain `u` event).

## 4. node-feature-discovery and kubelet device plugins

Sources:

- NFD source interfaces:
  https://github.com/kubernetes-sigs/node-feature-discovery/blob/c02da109d29b02633a8c81a4c5e648f19909dbb8/source/source.go#L28-L90 (tag v0.20.1)
- NFD customization guide (feature types, `local` feature files):
  https://github.com/kubernetes-sigs/node-feature-discovery/blob/c02da109d29b02633a8c81a4c5e648f19909dbb8/docs/usage/customization-guide.md#L99-L111
- NFD feature list: https://github.com/kubernetes-sigs/node-feature-discovery/blob/c02da109d29b02633a8c81a4c5e648f19909dbb8/docs/usage/features.md
- NFD hooks deprecation: release notes of v0.12.0 and v0.14.0
  (https://github.com/kubernetes-sigs/node-feature-discovery/releases/tag/v0.12.0,
  https://github.com/kubernetes-sigs/node-feature-discovery/releases/tag/v0.14.0)
- Device plugin API:
  https://github.com/kubernetes/kubelet/blob/v0.35.0/pkg/apis/deviceplugin/v1beta1/api.proto
  and https://github.com/kubernetes/kubelet/blob/v0.35.0/pkg/apis/deviceplugin/v1beta1/constants.go

How it works:

- NFD: a tiny base interface `Source{Name() string}` plus optional interfaces
  discovered by type assertion: `FeatureSource{Discover() error; GetFeatures()}`,
  `LabelSource{GetLabels(); Priority()}`, `ConfigurableSource`,
  `SupplementalSource{DisableByDefault()}`, `EventSource{SetNotifyChannel}`.
- Facts are separated from decisions. A source produces raw features of
  three types: **flag** (set of names, for example loaded kernel modules),
  **attribute** (key to value, for example kernel config), **instance** (list
  of attribute sets, for example PCI devices). Rules (`NodeFeatureRule`)
  later turn facts into labels.
- Probes read `/proc`, `/sys`, `/dev`, CPUID. External detectors write
  feature files into `features.d`, and NFD reads them. The guide asks writers
  to write a temp file and rename it, because NFD reads while files change.
- Hooks (running arbitrary executables) were deprecated in v0.12 and disabled
  by default in v0.14 in favor of feature files and the NodeFeature CRD.
- Device plugins: the plugin calls `Registration.Register` on
  `kubelet.sock`, then the kubelet calls `GetDevicePluginOptions` (capability
  bits `pre_start_required`, `get_preferred_allocation_available`) and
  `ListAndWatch`, a stream of `Device{ID, Health}` with `Healthy` /
  `Unhealthy`. Health can change at any time after registration.

Copy:

- NFD's interface shape: required `Name()`, everything else optional by type
  assertion. This is the same shape the reconcilex `PhaseHandler` /
  `Actor` / `Blocker` plan uses.
- Probe returns typed **facts** (flags, attributes, instances), and a
  separate pure function compares facts with the manifest's claim. The facts
  are useful on their own in `rc-kube modules --probe` and in tests (fake
  root directory, the way `nvidia.Discover(rootDir, environ)` already works).
- Probes are pure reads in Go. No shelling out to `nvidia-smi`, `lsmod`, and
  so on (the NFD hooks lesson: executing helpers is a security and
  portability problem).
- Health is a stream, not a one-time answer (device plugin). A Running
  module can later report `Failed` (GPU fell off the bus, dockerd exited).
- Capability negotiation as a small set of booleans the consumer asks for
  (`GetDevicePluginOptions`).

Avoid / pitfalls:

- NFD's per-node writes (labels, NodeFeature objects) are the API cost rc
  wants to avoid. rc's facts stay in the Pod and are pulled on demand.
- Device plugins must re-register after a kubelet restart (they watch for
  `kubelet.sock` being recreated). Any rc design where rc-kube pushes to a
  peer must handle the peer restarting. A pull design does not have this
  problem.

## 5. In-sandbox agents: kata-agent, E2B envd, OpenSandbox execd

Sources:

- kata-agent config:
  https://github.com/kata-containers/kata-containers/blob/4.5.0/src/agent/src/config.rs#L18-L60
  and #L400-L430 (`from_cmdline`)
- kata-agent capability report (`GetGuestDetails`, `AgentDetails`):
  https://github.com/kata-containers/kata-containers/blob/4.5.0/src/libs/protocols/protos/agent.proto#L406-L432
- E2B envd flags and `/init`:
  https://github.com/e2b-dev/infra/blob/2544447a8eb59c7f7c5f238a9a5cc6445d8912c7/packages/envd/main.go#L78-L136,
  https://github.com/e2b-dev/infra/blob/2544447a8eb59c7f7c5f238a9a5cc6445d8912c7/packages/envd/spec/envd.yaml#L17-L60
- E2B SDK version gates:
  https://github.com/e2b-dev/E2B/blob/3b5bddd7d9c47439c782a8e32d32eaf6b977c5d4/packages/js-sdk/src/envd/versions.ts
- OpenSandbox execd flags:
  https://github.com/alibaba/OpenSandbox/blob/15e6e057c761ae0b91e0fcd312eb34afe5d8868d/components/execd/pkg/flag/parser.go#L70-L158

How it works:

- kata-agent: static configuration from the guest kernel command line
  (`agent.log`, `agent.debug_console`, `agent.cdi_timeout`,
  `agent.visible_cdi_devices`, ...) or from a TOML file named by
  `agent.config_file` / `--config`. Per-container work then arrives over a
  ttrpc API (`CreateContainer`, ...). The agent reports what it can do through
  `GetGuestDetails` → `AgentDetails{version, init_daemon, device_handlers,
  storage_handlers, supports_seccomp, extra_features}`. The host asks, and
  the guest answers with facts.
- E2B envd: a few process-level flags (`-port`, `-isnotfc`, `-cgroup-root`,
  `-no-cgroups`). Per-sandbox values (env vars, access token, default user,
  volume mounts, lifecycle ID) arrive at runtime through `POST /init`. The
  reason is that one memory snapshot is resumed into many sandboxes, so
  per-sandbox data cannot be baked into the boot config. `/health` is a bare
  204. Capabilities are not reported. SDKs compare the envd **version**
  string with constants (`ENVD_COMMANDS_STDIN = '0.3.0'`, ...) to decide
  which calls to make.
- OpenSandbox execd: flags with environment overrides. `--runtime-init`
  gates the entrypoint on `POST /internal/init`.
  `--lifecycle-startup-status-file` writes the startup result to a file.
  Parts are switched off by configuration (`watch-max-streams 0 disables GET
  /files/watch`), not reported.

Copy:

- Split static "what this sandbox is" (boot config, rc: Pod Manifest) from
  per-instance or per-request data (E2B `/init`, kata ttrpc). For rc, the
  Pod Manifest must contain only what the Workspace Plan fingerprint covers,
  so a WorkspaceWarmPool Pod's manifest is right for every Workspace that
  claims it. Per-Workspace identity stays where it is today.
- A structured capability answer the outside can pull (kata
  `AgentDetails`). rc's `modules` listing is that answer.
- A startup result written to a file (execd) is the same idea as rc's
  termination-log "last will" below.

Avoid / pitfalls:

- Two configuration channels with silent precedence. In kata, if
  `agent.config_file` is on the command line, the file wins and the other
  `agent.*` parameters are not parsed (`return AgentConfig::from_config_file`
  inside the parameter loop). Give rc-kube one manifest channel. Do not
  also let existing flags override it.
- Gating on version strings instead of reported features (E2B SDK). A
  version tells you what the binary could do, not what this sandbox can do
  (an envd built with a feature on a host without the device). rc's manager
  must read module states, not compare rc-kube versions.
- Disabling parts with magic config values (`0 disables`) is invisible from
  outside. Make "disabled by manifest" an explicit listed state.

## 6. Go lifecycle libraries: uber fx and nekomeowww/bo

Sources:

- fx lifecycle: `go.uber.org/fx@v1.24.0` `internal/lifecycle/lifecycle.go`
  (Stop runs "backward from last successful OnStart"), `app.go`
  (`DefaultTimeout = 15 * time.Second`), `doc.go` (`optional:"true"` param
  tag), and https://uber-go.github.io/fx/lifecycle.html (retrieved
  2026-12-25: "hooks must not block to run long-running tasks
  synchronously"; OnStart in append order, OnStop in reverse).
- bo: `github.com/nekomeowww/bo@v1.1.1` (`bo.go`, `lifecycle.go`,
  `options.go`), read from the module cache. Used by
  `cmd/rc-kube/serve.go` and `internal/datad/gateway/runner.go`.

fx facts:

- OnStart hooks run **sequentially** in append order. Append order follows
  constructor dependency order, so dependencies start first. If an OnStart
  fails, fx stops the hooks that already started, in reverse.
- OnStop runs in reverse, sequentially, best effort (collects errors).
- Hooks must not block. Long-running work goes into goroutines started by
  OnStart.
- Optional dependencies are a struct tag on the params struct.

bo facts (v1.1.1 source):

- `Add(Runnable)`: all Runnables run **concurrently** (`callRunnable` starts
  one goroutine each).
- `Start()`: all OnStart hooks run **concurrently** (`callStartHook`, one
  goroutine each). Append order is not start order.
- OnStop: the hooks are reversed, then each runs in its **own goroutine**
  (`callStopHooks`), so no reverse ordering holds in practice.
- `Start()` returns nothing. The first start error is logged with `slog`
  and triggers stop. `serve.go` works around this with `recordErr` and a
  mutex.
- The start context has a 15 s timeout (`DefaultStartTimeout`). rc's hooks
  block for the server lifetime, so `serve.go` ignores the hook context and
  uses `command.Context()`. Start returns when every start hook returned, or
  on the first error, or on a signal.
- `Start()` installs its own SIGINT/SIGTERM handler. A second signal calls
  `os.Exit(1)`.
- Minor: `callRunnable` uses an unbuffered error channel, so a second
  failing Runnable's goroutine blocks forever.

Should rc-kube use bo for module ordering? **No.** bo has no ordering,
no readiness, and no result. It is a good "run these blocking servers until
a signal or the first error" shell, and that is how `serve.go` uses it now.
Module ordering, probes, readiness, and states belong in a small module host
in rc-kube. The host's long-running serve loops can still be handed to bo
(or to `errgroup` plus `signal.NotifyContext`, `golang.org/x/sync` is already
in `go.mod`) at the outer edge. Replacing bo there is a separate cleanup
candidate, not part of this slice.

Copy from fx without depending on fx: params structs for dependencies, the
"Start must not block; Serve runs in a goroutine" rule, rollback of started
modules in reverse on a required failure, and a per-module start timeout.

## 7. Delivering the manifest and reporting status with zero extra API calls

Sources:

- Termination message: `k8s.io/api@v0.37.4` `core/v1/types.go`, docs of
  `Container.TerminationMessagePath` and `TerminationMessagePolicy`
  (https://github.com/kubernetes/api/blob/v0.37.4/core/v1/types.go): "Will
  be truncated by the node if greater than 4096 bytes. The total message
  length across all containers will be limited to 12kb." `File` "will use
  the contents of terminationMessagePath to populate the container status
  message on both success and failure". `FallbackToLogsOnError` log output
  "is limited to 2048 bytes or 80 lines, whichever is smaller". "Cannot be
  updated." rc already trims to this limit in `enva/pkg/report/report.go`
  (`MaxTerminationLogBytes = 4096`).
- Annotation size: `k8s.io/apimachinery@v0.37.4`
  `pkg/api/validation/objectmeta.go`, `TotalAnnotationSizeLimitB = 256 * (1 << 10)`.
- Downward API: https://kubernetes.io/docs/concepts/workloads/pods/downward-api/
  (retrieved 2026-12-25). A single annotation (`metadata.annotations['<KEY>']`)
  is available as env or as a volume file. A downward API volume is updated,
  and env vars are not updated unless the container restarts.
- Projected volumes and `subPath`:
  https://github.com/kubernetes/website/blob/6c86b2a747d46c2d036fae011b0c7402a2133196/content/en/docs/concepts/storage/projected-volumes.md#L71-L72
  ("will not receive updates"). Update delay is "kubelet sync period + cache
  propagation delay" (configmap.md in the same commit).
- Argument size: https://github.com/torvalds/linux/blob/v6.12/include/uapi/linux/binfmts.h#L15
  (`MAX_ARG_STRLEN (PAGE_SIZE * 32)`, 128 KiB on 4 KiB pages, per single
  argument or env string). The total of argv plus envp is also bounded by
  `ARG_MAX` (see execve(2), https://man7.org/linux/man-pages/man2/execve.2.html).

Delivery options:

| Channel | Extra API calls | Size | Mutable | Notes |
| --- | --- | --- | --- | --- |
| Container arg (`--manifest=<base64url JSON>`) | none | 128 KiB per string | no (Pod spec) | Same pattern as `--services` and `--initialize-actions` today. Visible in `kubectl get pod -o yaml` and in `/proc/<pid>/cmdline` to processes in the container. |
| Env var | none | 128 KiB per string | no | Inherited by children unless removed (rc already strips service env in `PrepareServices`). |
| Pod annotation + downward API volume file | none at create | 256 KiB for all annotations | yes, by one Pod patch | Only path to live reload without a new Pod. Update delay is the kubelet sync period. No updates when mounted by `subPath`. |
| Per-Workspace ConfigMap | one object per Workspace, plus watch/GC | 1 MiB | yes | Ruled out by the constraint. |

Status options:

- **Fatal, push, zero calls:** on a required module failure, rc-kube writes a
  compact JSON to `/dev/termination-log` and exits non-zero. The kubelet
  copies it into `status.containerStatuses[].state.terminated.message`, and
  after a restart into `lastState.terminated.message`. The manager already
  watches Pods. Keep it under 4096 bytes per container. The 12 KiB total is
  shared by all containers, and a Workspace Pod with a Docker sidecar uses
  two.
- **Last will:** rewrite the same file (atomically) on every module state
  change, so an unexpected exit (OOM kill, panic) still leaves the last known
  module table in the container status. Policy `File` reports it on success
  exits too, so the manager must look at the exit code before treating it as
  an error. Use `FallbackToLogsOnError` only if the file can be empty.
- **Readiness, push, zero rc calls:** the existing `/healthz` readiness
  (`--health-listen`) returns not-ready until required modules are Running.
  The kubelet sets the Pod `Ready` condition. This says "not ready", but not
  why.
- **Live detail, pull:** `rc-kube modules` over the existing local socket,
  and the same response over the existing Data Plane path for `rcctl` and
  the gateway. No Kubernetes API traffic, and no peer re-registration
  problem.
- Ruled out: Pod readiness gates and custom Pod conditions (someone must
  patch Pod status), Events from the Pod (API writes and RBAC for the Pod),
  per-node feature objects (NFD's cost).

## Recommendation

### Module interface

A small required interface, with optional interfaces found by type assertion
(NFD, containerd, and the reconcilex `PhaseHandler`/`Actor`/`Blocker` plan):

```go
// Module is one in-Pod part that the Pod Manifest can turn on.
type Module interface {
	Name() Name
}

// Prober checks the host facts that the RuntimeDefinition claims.
type Prober interface {
	Probe(ctx context.Context, host Host) (Facts, error)
}

// Starter starts the module. Start must not block; long-running work
// runs in Serve.
type Starter interface {
	Start(ctx context.Context) error
}

// Server runs the module's long-running loop until ctx ends.
type Server interface {
	Serve(ctx context.Context) error
}

// Readier reports when a started module serves.
type Readier interface {
	Ready(ctx context.Context) error
}

// Stopper releases what Start acquired.
type Stopper interface {
	Stop(ctx context.Context) error
}
```

- A one-shot module (GPU CDI spec writer) implements `Prober` and `Starter`
  only. A daemon (dockerd via `docker-lazy`, Data Plane listeners) adds
  `Server`, `Readier`, `Stopper`.
- `Requires` is not a method. It is data in the host's registration table,
  next to the module, like the reconcilex table rows that keep `Owns`/`Needs`
  and name the handler:
  `{Module: gpuCDI, Requires: nil}`, `{Module: docker, Requires: []Name{gpuCDI}}`.
  The host validates names and cycles when it is built.
- `Host` is the injected boundary for probes: root directory (default `/`),
  `fs.FS` or a stat/open function, `/proc/self` readers, and the environment.
  `nvidia.Discover(rootDir, environ)` already follows this shape, so tests run
  against a fake root.
- Constructors follow the planned phase handler pattern, without importing fx:

```go
type NewDockerModuleParams struct {
	Manifest manifest.Docker
	Runner   ProcessRunner
}

func NewDockerModule() func(params NewDockerModuleParams) (*DockerModule, error) {
	return func(params NewDockerModuleParams) (*DockerModule, error) {
		return &DockerModule{mode: params.Manifest.Mode, runner: params.Runner}, nil
	}
}
```

  Outer arguments carry variants. Params carry dependencies. Fields are
  private. Handler fields hold only long-lived dependencies.

### Required vs optional

- The Pod Manifest lists each module with `required` (bool). A Feature the
  workload requested and the manager enabled is `required: true`. This
  follows ADR 0016: never run with less than was asked.
- rc-kube's own core (supervisor, local socket) is not a manifest entry. It
  always runs.
- A module not in the manifest is `Disabled` and does not run its Probe.
- Probe failure: optional → `Unavailable` with reason, keep running
  (systemd Condition). Required → fatal (systemd Assert, containerd
  `required_plugins`).
- Start or Ready failure, or a timeout: optional → `Failed`, keep running.
  Required → stop started modules in reverse, write the termination log,
  exit non-zero. The kubelet restarts the container, and CrashLoopBackOff
  makes the failure visible. rc-kube does not add its own retry loop.
- Dependency not Running → the dependent is `Unavailable` with reason
  `DependencyUnavailable` (unlike systemd `Requires=`). Independent modules
  continue (s6-rc).

### State model

`Disabled`, `Unavailable`, `Starting`, `Running`, `Failed`, each with
`Reason` (CamelCase, closed set: `NotInManifest`, `ProbeFailed`,
`DependencyUnavailable`, `StartFailed`, `StartTimeout`, `Exited`) and a
`Message` that includes the fact that failed, for example
`no /dev/nvidia[0-9]* device node; RuntimeDefinition claims GPU mode HostDevice`.
Keep the probe Facts on the record.

Transitions: `Disabled` (terminal); `Unavailable` (terminal for this
container run); `Starting → Running | Failed`; `Running → Failed` (a Serve
exit or a health stream). No `Stopped` state is reported. Shutdown is not a
module outcome.

`rc-kube modules` (lsmod-like):

```
NAME        REQUIRED  STATE        REASON                 SINCE
gpu-cdi     yes       Running                             12s
docker      yes       Running                             10s
dataplane   yes       Running                             11s
lxcfs       no        Unavailable  ProbeFailed            12s
```

`rc-kube modules --probe` runs probes only and prints Facts (the
`systemd-analyze condition` equivalent). Output uses `pkg/output` (table,
JSON, YAML).

### Probe catalogue

Pure Go reads, no exec of helper binaries. Where `golang.org/x/sys/unix`
has the constant, use it instead of hand-coding the value (AGENTS.md
provenance rule).

| Probe | Fact | How | Source |
| --- | --- | --- | --- |
| NVIDIA device nodes (HostDevice, NVProxy) | instance list of `/dev/nvidia[0-9]*`, plus `nvidiactl`, `nvidia-uvm` present | glob + stat char device; reuse `pkg/cdi/dind/nvidia.Discover` | existing package |
| VFIO (VFIO mode) | `/dev/vfio/vfio` plus group nodes | stat char device | https://github.com/torvalds/linux/blob/v6.12/Documentation/driver-api/vfio.rst |
| `/dev/kvm` | usable KVM | open `O_RDWR`, `ioctl(KVM_GET_API_VERSION)` must return 12 | `KVM_API_VERSION 12`, `KVMIO 0xAE`, `KVM_GET_API_VERSION _IO(KVMIO, 0x00)`: https://github.com/torvalds/linux/blob/v6.12/include/uapi/linux/kvm.h#L17 and #L634-L662. Not in x/sys, so hand-coded with this provenance. |
| `/dev/fuse` | usable FUSE | stat char 10:229, open `O_RDWR` | https://github.com/torvalds/linux/blob/v6.12/Documentation/admin-guide/devices.txt#L365 |
| cgroup v2 | unified hierarchy, own cgroup path, available and delegated controllers, writable | `statfs(/sys/fs/cgroup).Type == unix.CGROUP2_SUPER_MAGIC`; `/proc/self/cgroup` `0::<path>`; `cgroup.controllers`, `cgroup.subtree_control`; access W_OK | https://github.com/torvalds/linux/blob/v6.12/Documentation/admin-guide/cgroup-v2.rst |
| User namespaces | can create a user namespace; already inside one | `/proc/self/uid_map` (not `0 0 4294967295` means nested); `/proc/sys/user/max_user_namespaces > 0`; then an actual `unshare(CLONE_NEWUSER)` attempt in a re-exec of rc-kube itself, because LSM policies can deny creation even when the sysctl allows it | user_namespaces(7): https://man7.org/linux/man-pages/man7/user_namespaces.7.html |
| Effective capabilities | `CapEff`, `CapPrm`, `CapBnd` sets | parse hex masks in `/proc/self/status`; bits from `unix.CAP_SYS_ADMIN` (21), `CAP_NET_ADMIN` (12), `CAP_MKNOD` (27), `CAP_SETUID` (7), `CAP_SETGID` (6) | proc_pid_status(5): https://man7.org/linux/man-pages/man5/proc_pid_status.5.html; https://github.com/torvalds/linux/blob/v6.12/include/uapi/linux/capability.h |
| Block devices | each manifest device path is a block device; size; read-only | stat `S_IFBLK`; `/sys/dev/block/<maj>:<min>/size`, `ro` | https://github.com/torvalds/linux/blob/v6.12/Documentation/ABI/stable/sysfs-block |
| lxcfs | which `/proc` files are lxcfs views | `/proc/self/mountinfo` entries with fstype `fuse.lxcfs` for `/proc/meminfo`, `/proc/cpuinfo`, `/proc/stat`, `/proc/uptime`, `/sys/devices/system/cpu/online`; parse with `github.com/moby/sys/mountinfo` (already an indirect dependency) | https://github.com/lxc/lxcfs/blob/v7.0.0/README.md#L12-L22 |
| SPIFFE delivery | Workload API socket present, or credential files present | stat socket / files named by the existing `dataPlaneOptions` flags | existing `providerspiffe` package |

Mapping to Features (the claim each probe verifies):

- Docker `Unprivileged`: user namespaces creatable, cgroup v2 with delegated
  controllers writable, `/dev/fuse` when the storage driver needs it.
- Docker `Privileged` / `UnsafePrivileged`: `CapEff` has `CAP_SYS_ADMIN`,
  cgroup writable.
- GPU `HostDevice` / `NVProxy`: NVIDIA device nodes. `VFIO`: VFIO nodes.
- DataPlane `CSI` / `PodCertificate`: SPIFFE delivery files or socket.

On Windows (Hyper-V Workspaces), Linux probes return `Unavailable` with
reason `ProbeFailed` and a message naming the OS. The probe is not
silently skipped. Build tags keep Linux syscalls out of Windows builds.

### Manifest delivery

- One versioned document, `apiVersion` plus a module list
  (`name`, `required`, mode, and module-specific settings). The manager
  renders it from the `EnabledFeature` list `decideFeatures` returns.
- Deliver it as one base64url JSON argument (`--manifest`), matching
  `--services`. Zero API calls, fixed for the container's life, and covered by
  the Pod spec the manager already renders.
- The manifest holds no secrets (it is readable from `/proc/<pid>/cmdline`
  and the Pod object). It holds only values the Workspace Plan fingerprint
  covers, so WarmPool Pods stay valid for any claimer.
- Migration: existing flags (`--execd-listen`, ...) and subcommands stay as
  the module's settings source until the manifest replaces them. The
  manifest must not run alongside the flags with a silent precedence (kata
  pitfall). When `--manifest` is set, conflicting legacy flags are an error.
- Size budget: keep it far under 128 KiB (one `MAX_ARG_STRLEN`). Feature
  decisions are a few hundred bytes.

### Status reporting

- Fatal: termination log (compact JSON, at most 4096 bytes, trimmed the way
  `enva/pkg/report` trims) plus a non-zero exit. The manager reads
  `state.terminated` / `lastState.terminated` from the Pod it already
  watches, and maps it to a Workspace condition. This is the only push.
- Last will: rewrite the termination log on every state change.
- Not ready: the existing `/healthz` readiness waits for required modules.
- Detail: pull through `rc-kube modules` (local socket) and the Data Plane
  for `rcctl`. No Kubernetes API writes from the Pod.

### Defer (record as TODO / NOTICE markers at the deferral sites)

- **Live reload** of the manifest (annotation + downward API volume +
  re-plan). Pod args are immutable. ADR 0016 already replaces Pods when the
  plan fingerprint changes, so reload adds risk without a current need.
  Trigger: a Feature whose mode must change without a Pod replacement.
- **Push of non-fatal module states** to the manager (Pod status patches,
  Events). Trigger: a dashboard or controller decision that needs
  `Unavailable` optional modules without a pull.
- **Health streams for Running modules** beyond Serve exit (for example GPU
  Xid errors, as device plugins report `Unhealthy`). Trigger: a real failure
  report that a Running GPU silently broke.
- **Replacing bo** with `errgroup` plus `signal.NotifyContext` in `serve.go`.
  This is a cleanup candidate, separate from the module slice.
- **Version-gated client behavior.** Do not add it. Clients read module
  states.

## Candidate next slices

1. `rc-kube modules --probe` with the probe catalogue and Facts only, with
   no behavior change. It makes the gap visible on real clusters first.
2. The module host (graph, states, required/optional, termination log) with
   the GPU CDI writer as the first module, replacing the ignored
   `EnsureSpec` error in `docker_lazy.go`.
3. Manager side: render `--manifest` from `EnabledFeature`, read the
   termination message into a Workspace condition.
