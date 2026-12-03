# In-sandbox setup capture for `WorkspaceSetupJob`

> Status: owner chose the direction (gVisor, root allowed, captured OCI layer) on
> 2026-12-02; this note is the design for the first slices.
> Supersedes: the BuildKit backend of
> [Spec 2](2026-11-30-rc-envbuilder-setup-operators-spec.md) and
> [ADR-0014](../../../adr/0014-build-envspecs-with-workspace-setup-jobs.md) once
> it lands. The `WorkspaceSetupJob` API contract stays.

## Problem

The BuildKit backend shares one rootless `buildkitd` across tenants. Most of
its open problems come from that sharing: `--oci-worker-no-process-sandbox`
(no cancellation, RUN steps see other builds' processes), an unauthenticated
daemon port, and cache scoping. It is also a second runtime to operate next to
the device runtime, and its logs live in the daemon, not with the build.

Users only need a place to customize their image: run their setup scripts and
install system packages as root, keep the result so devices start fast, and
read the setup log when a script fails. Build and runtime are trusted equally.

## Decision

Run the setup in the same kind of sandbox the device runs in, and let
`rc-kube` capture what the setup changed as one OCI layer:

1. The build Pod runs the **base image itself** as root under the configured
   `RuntimeClass` (gVisor in production). An init container copies `rc-kube`
   into an `emptyDir`, as Workspace Pods already do.
2. `envbuild run` records the root filesystem, runs the EnvSpec steps in
   place (packages, Dev Container Features, `run` layers, overlays installed
   at their mount path), then records it again.
3. The difference becomes one OCI layer (changed entries plus whiteouts for
   deleted paths). `rc-kube` appends it to the base image, sets the image
   config the compiler already derives, and pushes `envRepository:<buildKey>`.
4. Status is unchanged: `resolvedEnv.image`, `steps`, `cacheStats`,
   `phaseDurations`, `failedStep.logTail`. devices-api and Cloud need no change.

Rejected for now:

- `runsc tar rootfs-upper` on the node: exact and fast (~1 s for 494 MB), but
  needs a privileged node agent with runsc state access and only works under
  gVisor.
- `runsc fscheckpoint` / `dev.gvisor.tar.rootfs.upper`: restore only with the
  same runsc binary, or a host file path on every node.
- System directories on a PVC: apt ~6× slower and freezes the base `/usr`.

## Evidence

Dev cluster, gVisor `runsc` release-20261102.0, `ubuntu:24.04`, root
`apt-get install build-essential jq`:

| Step | Time |
| --- | --- |
| Walk rootfs before (3,443 entries) | 0.19 s |
| apt install | 34 s |
| Walk rootfs after (10,022 entries) | 0.18 s |
| Diff (7,018 changed, 4 deleted) | 0.03 s |
| tar + gzip (171 MB) | 5.5 s |

The layer (changed entries from `tar --no-recursion`, plus whiteouts for the
two deleted top-level paths) was appended to the base image with
`crane append`, pushed, and booted on another node under gVisor and under runc.
Both passed: `jq`, `gcc` and `make` present, `dpkg --audit` clean, both
deleted paths gone, a C program compiled and ran, and a further
`apt-get install tree` worked (4 s gVisor, 7 s runc).

## Capture implementation: own code vs. umoci

`pkg/fslayer` is about 650 lines with no dependencies. Maintained projects
that capture a layer in place were checked: kaniko is archived (a fork gets
security fixes only), coder/envbuilder is in maintenance mode, and buildah
needs its own storage driver. `umoci repack` (go-mtree manifest, diff,
`layer.GenerateLayer`) does the same job and was tried behind the same
`fslayer` API, against the same tests and the same kind build:

| | Own code | umoci v0.6.0 + go-mtree |
| --- | --- | --- |
| Own code (non-test) | ~650 lines | ~390 lines |
| New modules | 0 | 16 (`go.sum` +105 lines) |
| Capture after the steps (5.5k paths, 343 MB) | 0.44 s | 0.93 s, plus hashing every file when recording before |
| Workarounds needed | none | go-mtree descends into excluded directories (walks `/proc`, fails on vanishing files); a whiteout for every path below a deleted directory, including below a path that became a file (invalid layer); `tar_time` loses sub-second directory changes |
| Result | — | Same content; leaves out 11 entries whose only change was mtime (apt/dpkg lock files, debconf cache, directories) |
| API stability | ours | Go API unstable until umoci 1.0 |

Kept the own code. The spike lives on branch `spike/fslayer-umoci`.

## Capture rules

- Walk with `lstat`, never following symlinks. Skip every mount point listed
  in `/proc/self/mountinfo` except `/` (this drops `/proc`, `/sys`, `/dev`,
  Kubernetes-managed `/etc/hosts`, `/etc/resolv.conf`, `/etc/hostname`, secret
  and `rc-kube` mounts), plus the build's own scratch directory.
- An entry changed when its type, size, mode, uid, gid, mtime, ctime or
  symlink target differs. ctime catches writes that restore mtime.
- A deleted directory gets one whiteout; its children get none. A path that
  changed type is written as the new entry (OCI replaces it).
- Changed entries sharing an inode are written as tar hardlinks to the first.
- Keep `security.capability` and `user.*` xattrs (PAX `SCHILY.xattr.*`).
- Entries are written in lexical order so the same tree gives the same layer.

## Overlays

Overlays stay separate read-only images mounted with `ImageVolume`
(`WorkspaceSetup`), so environments with different bases share one
toolchain:

- `oci` and `weights` overlays mount `ref`, resolved to its digest in the
  prepare stage.
- `pixi` and `proto` overlays carry their inputs inline in `files`
  (`pixi.toml` and an optional lockfile, or `.prototools`; at most 192 KiB).
  Their key covers the files and platform but not the base image. On a
  registry miss the run stage writes the files to the mount path
  (`/opt/rc/setups/<name>` by default), installs with the pixi or proto
  binary that the envbuild image ships under `/usr/local/libexec/envbuild`
  (with a CA bundle, since base images may have none), captures the mount path as
  the overlay's own layer, and records its activation (pixi `shell-hook
  --json`; proto `bin` plus each tool's own `bin`). The publish stage pushes
  it as a single-layer image under the setup repository with the activation
  in an image label, so a later hit reads it back.
- The environment layer skips overlay mount paths, and an environment hit
  still builds overlays the registry lacks.
- `nix` overlays are not built yet.

The EnvSpec reaches the build Pod as a file from a ConfigMap owned by the
WorkspaceSetupJob, since inline files can exceed an environment variable.

## Pod shape

| Container | Image | User | Mounts |
| --- | --- | --- | --- |
| `envbuild-install` (init) | envbuild | non-root | copies `envbuild` into an emptyDir |
| `setup-prepare` (init) | envbuild | non-root | `prepared/` read-write, spec file, registry credentials and CA |
| `setup-run` (init) | EnvSpec base image | root | envbuild (read-only), `prepared/` read-only, `output/` read-write, spec file, build secrets |
| `setup-publish` | envbuild | non-root | `prepared/` and `output/` read-only, spec file, registry credentials and CA |

- The root stage never sees registry credentials and cannot change what
  publish trusts: publish reads `prepared/` (written by prepare) and only
  fixed regular files from `output/`, never paths recorded there.
- `runtimeClassName` from `--setup-runtime-class`. Without one the
  controller refuses root setups unless `--setup-allow-default-runtime`
  allows the default runtime (development only, for example kind).
- The Pod runs on a node of the EnvSpec platform (`kubernetes.io/os` and
  `kubernetes.io/arch`) and pulls a base image referenced by tag every time,
  because publish appends to the digest prepare resolved.
- No service account token. The EnvSpec comes from a ConfigMap owned by the
  WorkspaceSetupJob; `--envbuild-image` selects the envbuild image.

## Code layout

The builder is its own Go module, `envbuild/`
(`github.com/nekomeowww/rc/envbuild`), so it can leave this repository as
its own project. It imports nothing from rc; rc requires it through a
`replace` directive and the root `go.work`.

| Path | Responsibility |
| --- | --- |
| `envbuild/cmd/envbuild` | The `envbuild` binary: `prepare`, `run`, `publish`, `install` |
| `envbuild/internal/cli` | Stage commands and the files they hand over |
| `envbuild/pkg/envspec` | EnvSpec schema, validation, devcontainer.json import, repository detection, build keys |
| `envbuild/pkg/fslayer` | Root filesystem snapshot, diff, and OCI layer writer |
| `envbuild/pkg/builder` | The three stages, step planning, overlays, secret redaction |
| `envbuild/pkg/feature` | Dev Container Feature fetching, validation, ordering, extraction |
| `envbuild/pkg/registry` | Registry client and appending a layer to a base image |
| `envbuild/pkg/report` | BuildResult, progress events, the termination log the controller reads |
| `images/envbuild` | envbuild plus pinned pixi, proto, and a CA bundle |

rc keeps the Kubernetes side: the `WorkspaceSetupJob` and `WorkspaceSetup`
APIs and controllers, and rendering the build Pod.

## Slices

1. `pkg/fslayer`: filesystem snapshot, diff, and layer writer (pure Go,
   unit-tested on a temp dir tree).
2. `envbuild` in-place executor: run the compiled steps without
   BuildKit, capture, append, push; same `BuildResult` termination log.
3. Controller: render the new Pod shape, `--setup-runtime-class`; e2e on kind
   with the development flag.
4. Remove the BuildKit backend (`buildkitd` discovery, cache repository, OOM
   attribution of the daemon).
5. Setup logs to object storage with a short TTL (`pkg/logsink`).
6. GPU devices: HAMi CDI with gVisor `nvproxy`.
7. Port-forward into gVisor devices.

## Verification

Kind cluster (arm64 node, default runtime with the development flag
`--setup-allow-default-runtime`), local plain-HTTP registry, controller and
rc-kube built from this branch, EnvSpec `ubuntu:24.04` + apt `jq
build-essential` + a run step that writes `/opt/v2-marker`, deletes
`/usr/share/doc/bash`, and checks a build secret:

| Case | Result |
| --- | --- |
| Build | Succeeded; steps 70.5 s, capture 0.44 s (5,567 paths, 1 deletion, 343 MB), push 5.1 s; secret reached the step |
| Built image | `jq`, `gcc` present, marker present, deleted path gone, `dpkg --audit` clean, no secret value and no work dir in the image, `User 1000:1000`, `WorkingDir /workspace`, base `PATH` kept |
| Same spec again | Succeeded from the registry HEAD hit, same digest, no steps run |
| Unknown apt package | Failed with `failedStep` `install-packages` and apt's error in `logTail` |

Overlays, on the same kind cluster with `ubuntu:24.04` + apt `jq` and
three overlays (pixi `python = "3.12.*"`, proto `node = "22.11.0"`, oci
busybox):

| Case | Result |
| --- | --- |
| Build | Succeeded in 49 s; overlays built in 34 s and pushed in 5.6 s; three `WorkspaceSetup`s published |
| Workspace with the environment image and the three setups | Ready; as uid 1000 after rc's activation: Python 3.12.16 from the pixi overlay, node v22.11.0 and npm 10.9.0 from the proto overlay, busybox from the oci overlay, `jq` from the environment image; overlay mounts are read-only |
| Second environment, other apt package, same overlays | Only the package step ran (8 s); all three overlay digests identical to the first build |

Found by the e2e run and fixed: pixi panicked without system CA
certificates in `ubuntu:24.04`, and proto needs `proto-shim` in
`$PROTO_HOME/bin` to create shims.

Dev cluster under gVisor (`runsc` release-20261102.0, amd64 node), controller
with `--setup-runtime-class`, private registry with a private CA, the same
EnvSpec as above plus `build-essential` and the three overlays:

| Case | Result |
| --- | --- |
| Build | Succeeded in 280 s: apt 52 s, pixi overlay 11 s, proto overlay 117 s (mostly the Node download), capture 4.4 s (5,925 paths, 367 MB, about 10× runc), pushes 78 s; secret reached the step |
| Pod | Root stage mounts only rc-kube, the work dir, the spec file and build secrets; registry credentials and CA only in the non-root prepare and publish stages; no spec in environment variables |
| Second environment, same overlays | 43 s, only the package step ran; overlay digests identical |
| Unknown apt package | Failed with `failedStep` `install-packages` and apt's error |
| Device: Workspace under gVisor with the environment image and the three setups | Ready; as uid 1000: Python 3.12.16 with working HTTPS, node 22.11.0 and npm 10.9.0, busybox, `jq` and `gcc` from the environment, the deleted path gone, no secret in the image, overlays read-only |
