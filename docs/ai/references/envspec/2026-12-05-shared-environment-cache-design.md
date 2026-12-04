# Shared environment cache: toolchains, project environments, and caches as sealed artifacts

Status: draft for owner review. Nothing here is implemented. **Call** marks the author's decisions; everything else is an owner decision or a measured fact.

Related notes:

- Builds on [Environments: the script is the Environment](2026-12-04-environments-multi-env-design.md).
- Storage numbers come from the [environment store storage evidence](2026-12-05-environment-store-storage-evidence.md).
- Detection gaps come from the repository detection benchmark (PR #234) and a six-repository Workspace trial summarized in section 8.

## Goal, principle, and boundary

**Goal.** Nobody repeats work a teammate already did: `pnpm install`, `npx` / `pnpm dlx`, `pixi install`, `mise install`, rustup. It should feel like one well-cached machine.

**Principle (owner).**

- Workspaces are stateless compute.
- Environments are immutable, versioned artifacts that Workspaces clone or mount.
- Nothing needs real-time sharing, so nothing is optimized for shared mutable state.

**Boundary.** enva and rc split the work as follows:

| Component | Owns |
| --- | --- |
| enva | Detection, installing as instructed (the target paths and variables are given to it), EnvSpec, image, overlay, fslayer |
| rc | Cache keys, deciding when to rebuild, storage, mounts, activation paths |

A Repository is not an environment. Its manifests and lockfiles only decide whether a cached artifact is still valid. Tasks (mise and pixi) are out of scope.

## 1. Layers and keys

| # | Layer | Examples | Key |
| --- | --- | --- | --- |
| 1 | System packages | apt packages, base image | Home environment image digest (unchanged) |
| 2 | Toolchains | node@22, python@3.12, rust, .NET SDK | backend, tool, resolved version, os/arch/libc, installer version |
| 3 | Project environments | `node_modules`, pixi environments, `.venv` | project ID, project directory, checkout path, kind, environment name, input digests, layer-2 keys, platform, installer version |
| 4 | Cache snapshots | pnpm store + metadata, uv/pip/npm caches, cargo registry | the layer-3 key the snapshot was taken with |

**Project ID.** The project ID is the normalized remote URL plus the project directory's path from the repository root. enva reads it from `.git/config` and never runs git.

- **Call:** a directory with no remote gets a local ID, and its artifacts are not shared.

**Checkout path.** The checkout path is in the layer-3 key (**Call**). The six-repository trial showed why:

- A pixi environment built against a staged copy of the project imported that copy instead of the user's checkout.
- Edits to the checkout did not run.
- pixi editable installs, uv `.pth` files, and `pyvenv.cfg` all embed absolute paths, even with uv's `--relocatable` ([uv#5515](https://github.com/astral-sh/uv/pull/5515), [uv#15751](https://github.com/astral-sh/uv/issues/15751)).

So layer 3 is built against the real checkout path. rcctl mounts repositories at `/workspace/<repository>`, so Workspaces of the same project share the same path and the same key.

## 2. Storage model

**Call: no shared RWX store.** Writing installs to NFS is not usable:

| Tool | Cold populate on NFS | Same populate on block storage |
| --- | --- | --- |
| pnpm | 1107 s | 14 s |
| mise | 1501 s | 14 s |
| pixi | failed twice | 112 s |

NFS reads were tolerable once the store was warm, but file walks ran 20–40x slower than local disk.

### 2.1 Sealed artifacts as OCI images (primary)

1. **One builder Pod per key.** It installs on block storage: an emptyDir on the node, or an RWO volume.
2. **It publishes an immutable OCI image** tagged with the key, holding layers 2, 3, or 4.
3. **Workspaces mount it read-only with ImageVolume** ([Kubernetes docs](https://kubernetes.io/docs/tasks/configure-pod-container/image-volumes/)).

Measured costs:

- **Mount:** about 2 s when the image is already on the node. The first pull costs about 90 s per node per digest, for a 5 GB environment (1.9 GB gzipped).
- **Publish:** 315 s for the same environment. It happens off the critical path.
- **Portability:** the same mechanism works on the bare-metal cluster and the managed cloud cluster, across zones.

### 2.2 First Workspace for a new key

**Call:** a Workspace never waits for a publish.

- If no sealed image exists yet, the Workspace installs locally into its own emptyDir. Cold local installs took 10–67 s in the evidence.
- The builder publishes in parallel.
- Later Workspaces mount the image.
- Only the builder's output is ever shared. A Workspace's own install is never published.

### 2.3 Snapshot clones (optional accelerator)

Where a storage class supports cheap clones, the builder also leaves a VolumeSnapshot, and Workspaces get clones from a warm pool. A ZFS-backed iSCSI class measured:

| Step | Time |
| --- | --- |
| Snapshot | 4 s |
| Bind a new clone | about 27 s |
| Attach and mount | about 11 s |
| After that | local-disk speed |

- The warm pool hides the bind time, which leaves about 11 s on the start path.
- **Call:** this is off by default and enabled per storage class.
- **Not recommended on EBS.** Snapshot clones took about 55 s to ready, and reads were 4–6x slower than a hydrated volume for 15–20 minutes while blocks lazy-loaded. That is no better than a cold install.

### 2.4 Caches inside a Workspace

**Call:** caches live in a per-Workspace emptyDir.

- **Writable seed.** When a tool needs a writable store, the cache is seeded by copying the project's sealed cache image at start. pnpm is the main case: its SQLite `index.db` refuses a read-only store. Copying the store took 4.5 s, and `--offline` then installed in 2.9 s.
- **Read-only otherwise.** mise reads toolchains from a read-only directory through `MISE_SHARED_INSTALL_DIRS` ([mise settings](https://mise.jdx.dev/configuration/settings.html)), which gave an 8 KB local footprint. A read-only `MISE_DATA_DIR` fails, because mise rebuilds shims there.
- **Never install into NFS.**

### 2.5 Fallback

- **Without ImageVolume or a registry,** Workspaces replay with cold local installs, the existing Replay materialization.
- The Workspace reports `EnvironmentCache=False` with reason `NoArtifactStore`.

## 3. Per-tool mechanics

| Tool | Built by the builder | In the Workspace |
| --- | --- | --- |
| mise (layer 2) | `MISE_DATA_DIR=/opt/rc/tools/<key>` | Image mounted at `/opt/rc/tools/<key>`; `MISE_SHARED_INSTALL_DIRS` points at its `installs`. Pin a mise that includes [mise#15858](https://github.com/jdx/mise/pull/15858) |
| rustup and cargo (layer 2) | `RUSTUP_HOME` and `CARGO_HOME` under `/opt/rc/tools/<key>`. The trial found rustup had installed into the builder's `$HOME`, leaving the environment empty | `RUSTUP_HOME` read-only from the image. `CARGO_HOME` is a writable emptyDir seeded from the layer-4 cargo registry. **REVIEW:** rustup on a read-only home with `RUSTUP_TOOLCHAIN` set |
| pnpm (layers 3 and 4) | `virtualStoreType: global` ([pnpm git-worktrees](https://pnpm.io/git-worktrees)); `storeDir` and `cacheDir` (the metadata `--offline` needs) in the cache image | Cache seeded writable at a fixed path; `pnpm install --frozen-lockfile --offline` in the checkout writes only symlinks (1.0 s measured) |
| pixi (layer 3) | `pixi install --locked --manifest-path /workspace/<repo>/<dir>/pixi.toml` (or `pyproject.toml` with `[tool.pixi]`) against the real checkout, with `detached-environments=/opt/rc/envs/<key>` and the package cache on the same filesystem, so hard links work | Image at `/opt/rc/envs/<key>`. Activation comes from `pixi shell-hook --json`. Every pixi environment is a key, built on first use and then reused |
| uv (layer 3) | `UV_PROJECT_ENVIRONMENT=/opt/rc/envs/<key>/venv`, `uv sync --frozen` against the checkout, so editable `.pth` files point at the live checkout | Read-only venv. When the lock drifts, it switches to a writable venv in the emptyDir, synced from the seeded uv cache |

- **Call:** layer 3 covers pnpm, pixi, and uv first.
- **TODO:** npm, yarn, bun, and Elixir `deps` get layers 2 and 4 only, until the e2e set shows that a layer-3 artifact pays off.

## 4. Planning, triggers, and activation

**Workspace start.**

1. A short plan Pod mounts the Workspace's Worktrees before the runtime Pod starts. It runs `rc-kube env plan`, which:
   - detects every project directory, including nested ones (the trial missed a nested `mise.toml` and 12 nested pixi projects);
   - computes the keys.
2. The controller looks up the sealed image for each key.
3. It mounts the hits, queues a builder for each miss, and starts the runtime Pod.
4. An init step installs the misses locally (section 2.2).

**Result transport.** The trial's builds failed after installing because a CUDA environment's activation alone exceeded the 4096-byte termination log.

- Plans and build results go through the Pod log, read with `pods/log` and capped at 256 KiB.
- The termination log holds only a status and a digest.
- Activation never goes into an API status. It lives in the artifact as `activation.json`, and rc-kube reads it at activation time.

**Mid-session.** Image mounts are fixed for the life of a Pod.

- `rc env sync [DIR]` installs locally from the seeded caches.
- The next start plans the new key and publishes it.
- **Call:** there is no request path from a Workspace to the controller. This keeps Workspaces stateless and the builder single.

**Triggers (Call).**

| Trigger | Does |
| --- | --- |
| Start | Plans, mounts, installs misses for Workspace Mounts |
| `rc env sync [DIR]` | The only way to install for other directories |
| cd hook | Read-only: re-hashes manifests (cached by mtime and size), activates a matching artifact, or prints one line suggesting `rc env sync` |

Prompt hooks must finish in milliseconds and must never run install scripts.

**Activation is directory-based** (the trial had to run `rc-env activate` by hand in every project):

- Entering a project directory applies its layer-3 environment and its layer-2 tools. Leaving the directory removes them.
- Order, lowest to highest: Home, the selected Prefix environment, the project's pixi environment, then mise. Mise sits above pixi, as the owner decided.
- The nearest project root above the current directory wins.

## 5. Concurrency, invalidation, garbage collection

- **One builder per key** (**Call**). Creating the record for a key (section 7) is the lock: `AlreadyExists` means someone else is building it.
  - Workspaces that start meanwhile install locally and do not wait.
- **Invalidation.** Keys are content addresses. A new lock, manifest, toolchain, or installer version produces a new key, and nothing is mutated.
- **GC (Call).** A key that no Workspace has referenced for `artifactTTL` (default 14 days) is deleted along with its image tag. Registry space is reclaimed by the registry's own GC. Pinned Workspaces keep their keys.

## 6. Security

- **The namespace is the boundary.** Records, builders, and registry repositories are per namespace, and no key is shared across namespaces.
- **Tampering is resolved by the single builder** (owner).
  - Workspaces never write shared artifacts.
  - The builder has no ServiceAccount token and no Credentials beyond the registry push secret.
  - It sees only the checkout read-only and its own output.
- **Install scripts from repository manifests** run only in the builder and in the Workspace's own local installs.
  - `rcctl workspace create --repo` counts as consent (owner). It prints a notice naming the manifests that will run.
  - `--no-install` skips installs.
- **mise repository code.** mise `[plugins]` and `exec` templates are code from the repository, so their tools are keyed into the project's layer 3, never the shared layer 2.

## 7. Mapping onto the existing stack

| Stays | Changes | New |
| --- | --- | --- |
| Home environments (layer 1), Draft and Commit, revisions, pinning, `rc-env` per-shell switching of Prefix environments, the ImageVolume and Replay materializations | Prefix environments become curated bundles that are attached explicitly. Activation moves out of status into the artifact (the 4 KiB lesson). The build Pod runs on block storage and publishes images | `rc-kube env plan` and `env sync`, the plan Pod, directory activation, seeded cache emptyDirs, the snapshot warm pool (optional), Workspace `spec.environmentCache: Enabled \| Disabled`, and controller flags for registry, TTL, and clone class |

**Call:** the record for each key is a managed, immutable WorkspaceEnvironment rather than a new kind. It needs three changes:

- `scope: Prefix`, `distribution.image` required;
- `spec.storage` optional when the image is the only cache;
- labels for the key and project.

The trial also found an empty revision 1 with a kept PVC for Prefix environments without an EnvSpec. Managed records must not create one.

## 8. Detection fixes

From the benchmark:

- mise templates are resolved by mise, never copied as versions.
- `idiomatic_version_file_enable_tools` is honored.
- `[env]` values come from `mise env --json`.
- `.tool-versions` keeps every version on a line.
- A `rust-toolchain` file written in TOML is parsed as TOML.
- Every pixi environment and feature is listed.
- Tools a pixi environment provides are not added again.
- Inputs are referenced by digest, never inlined.

From the six-repository trial:

- Rust workspace-inherited keys (`edition.workspace = true`) are parsed.
- `[tool.pixi]` in `pyproject.toml` is detected.
- mise per-tool `os` filters are kept.
- `[plugins]` are kept.
- `mise.lock` is honored.
- No dotnet version is invented from a `global.json` without `sdk.version`.
- A `.prototools` file that only declares plugins does not become an overlay.
- Nested projects are found.
- `NewFromDetection` no longer emits `overlays[].default` or `runtime.workdir`, which the builder and controller reject.

## 9. Acceptance

**The set.** plausible, hono, supabase/realtime, grafana, and rattler-build, pinned to the benchmark commits. One multi-repository Workspace exercises nested projects.

**A repository passes when:**

1. **First Workspace:** `rcctl workspace create --repo` reaches Ready, and the tools resolve at the expected versions.
2. **Second Workspace:** it mounts only sealed images, and its plan reports no installs.
3. **Lock change:** a changed lock produces a new key that is installed locally, and the next start mounts the published image.
4. **Race:** two Workspaces starting together on one key run exactly one builder.

**Timing.** `rc-kube env plan --report json` and `env sync --report json` record each layer's hit or miss and its duration. They are recorded, not asserted.

## 10. Delivery

Each PR carries its own tests.

1. **enva detection fixes** (section 8), with golden manifests.
2. **enva planning:**
   - `detect.Plan(fsys)` covering nested projects, units, and input digests;
   - installers that take target paths: pixi detached environments, uv project environment, pnpm global virtual store, mise data directory, and `RUSTUP_HOME` / `CARGO_HOME`;
   - activation written to `activation.json`.
3. **rc keys and artifact layout,** with unit tests.
4. **rc-kube:**
   - `env plan` and `env sync`;
   - Pod-log result transport;
   - directory activation in `rc-env`, with shell golden tests.
5. **API:**
   - managed WorkspaceEnvironment rules;
   - `spec.storage` optional for image-only records;
   - `spec.environmentCache`;
   - no empty revision 1.
6. **Controller:**
   - plan Pod, builder dedup, image lookup, ImageVolume mounts, seeded cache init, GC;
   - covered with envtest.
7. **rcctl:** `workspace create --repo` with its notice and `--no-install`.
8. **Optional snapshot warm pool.**
9. **e2e and an evidence note.**

## Questions for the owner

1. **A record per key:** should each sealed artifact be a managed WorkspaceEnvironment (the call above, which reuses build, image, and pinning code), or a new, smaller kind dedicated to cached artifacts?
2. **Registry:** sealed artifacts need an OCI registry that the cluster can push to. Is a per-cluster registry, configured on the controller, an acceptable requirement, or must a zero-registry cluster also share (through the snapshot accelerator only)?
