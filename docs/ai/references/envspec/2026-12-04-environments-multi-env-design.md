# Environments: The Script Is the Environment

Status: approved by the owner on 2026-12-04; the remaining choices were delegated to the builder (see "Left to the builder").

This design supersedes:

- the API and execution parts of
  [In-sandbox setup capture for `WorkspaceSetupJob`](2026-12-02-in-sandbox-setup-capture-design.md);
- open PRs #168 (enva CLI), #169 (enva image), #170 (WorkspaceSetup and
  WorkspaceSetupJob APIs), #171 (rc-kube), and #172 (controller).

The enva library (#167 and its split slices) is kept.

## Intent

An Environment is described by a script, the way a Dockerfile is a list of
`RUN` steps. Each step runs inside a Workspace's PVCs and mounts. Everything
else is optional machinery on top of the script:

| Layer | Dockerfile analogy | In rc | Platforms |
| --- | --- | --- | --- |
| Execute | `RUN` runs | Steps run on PVCs and mounts, as in today's `rcctl env` Draft editing | all |
| Record | writing the `RUN` lines | Commands typed in an edit session are recorded into EnvSpec steps | all |
| Capture | the filesystem layer behind a `RUN` | enva fslayer diffs the filesystem | Linux |
| Distribute | the OCI image | The captured diff is pushed as a layer and mounted or used as a base | Linux (ImageVolume) |
| Optimize per toolchain | none | pixi, proto, mise and similar are recorded as declarations (manifest and lock), not commands, and install under a mount prefix | per toolchain |

Consequences:

- **The EnvSpec is the source of truth.** PVC snapshots and images are caches
  derived from it, and they can be thrown away and rebuilt.
- **Every platform works by replaying the script.** Faster paths (cloning a
  PVC, mounting an image) are used where they exist.
- **enva is a library.** rc-kube runs its stages from one typed configuration
  file. There is no standalone binary or image.
- **Activation is derived and stored in status.** Users can only add to it,
  through `pathPrepend` and `shellHooks`.
- **A Workspace mounts several environments.** One is the default for new
  shells, and each shell can switch, like `conda activate`.

## Worked example

This example is the one agreed with the owner. In `rcctl env edit py`, the
draft PVC is mounted at `/home/user` over the base image, and the user runs:

```sh
sudo apt-get install -y libgl1                         # 1 system package
curl -fsSL https://pixi.sh/install.sh | bash           # 2 tool install
cd ~/proj && pixi init && pixi add python=3.12 numpy   # 3 toolchain
echo 'export HF_HOME=$HOME/.cache/hf' >> ~/.bashrc     # 4 config edit
ls && cat README.md                                    # 5 read-only noise
pixi add torch==9.9                                    # 6 fails, exit 1
```

**What each command writes**, as seen when capture is available:

| # | Writes | In the PVC? |
| --- | --- | --- |
| 1 | `/usr/lib/x86_64-linux-gnu/libGL.so.1`, `/var/lib/dpkg/status`, … | no, root filesystem |
| 2 | `~/.pixi/bin/pixi`, a PATH line in `~/.bashrc` | yes |
| 3 | `~/proj/pixi.toml`, `~/proj/pixi.lock`, `~/proj/.pixi/envs/default/**` | yes |
| 4 | `~/.bashrc` | yes |
| 5, 6 | nothing | — |

**`rcctl env commit py` shows the recording for review.** By default it drops
commands that wrote nothing or failed:

```
  ✓ 1  sudo apt-get install -y libgl1          (writes / outside home)
  ✓ 2  curl -fsSL https://pixi.sh/install.sh | bash
  ✓ 3  pixi init && pixi add python=3.12 numpy   → recognized as pixi
  ✓ 4  echo 'export HF_HOME=…' >> ~/.bashrc
  ✗ 5  ls && cat README.md                     (no writes, dropped)
  ✗ 6  pixi add torch==9.9                     (exit 1, dropped)
```

**The commit writes the EnvSpec,** using the existing schema where it can:

```yaml
system:
  packageManager: apt
  packages: [libgl1]                 # 1: recognized as an apt install
overlays:
  - name: proj
    kind: pixi                       # 3: recognized; manifest and lock, not the command
    files:
      pixi.toml: "..."
      pixi.lock: "..."
userSpace:
  setup:
    - name: pixi-install             # 2: unrecognized, kept verbatim
      run: curl -fsSL https://pixi.sh/install.sh | bash
    - name: hf-home                  # 4
      run: echo 'export HF_HOME=$HOME/.cache/hf' >> ~/.bashrc
```

**A revision holds the EnvSpec plus optional caches:**

- a snapshot of the draft PVC, holding the results of 2, 3 and 4;
- an OCI layer, when capture ran, which also holds the result of 1.

**How a new Workspace gets this revision:**

| Where | How |
| --- | --- |
| Linux, same cluster | Clone the PVC snapshot (2, 3, 4). Get 1 either by replaying the `system` part at first start or by using the captured image as the base |
| Linux, another cluster | Pull the OCI image |
| macOS, Windows | Replay the EnvSpec. Skip `system` (apt is Linux-only). Run 2 and 4. Run 3 as `pixi install --locked`, which works because `pixi.lock` covers several platforms |

## Goals

1. **Keep `WorkspaceEnvironment` and its Draft and Commit flow.**
   - Add command recording to edit sessions.
   - Commit writes a reviewed EnvSpec as well as the PVC snapshot.
2. **An Environment can also be created from an EnvSpec alone,** with no
   interactive session: written by hand, imported from devcontainer.json, or
   detected from a repository. The controller materializes it.
3. **Materialization has three paths, chosen per Workspace:** clone, image,
   or replay. Replay works on every OS.
4. **Close #168 and #169.**
   - The build stages run as `rc-kube` subcommands that use enva as a
     library.
   - Capture and push are optional, Linux-only distribution paths.
5. **`Workspace.spec.environments`** lists one home environment, any number of
   prefix environments, and an optional default. It replaces
   `spec.environmentRef`.
6. **Activation is derived and switchable per shell** in bash, zsh, sh, and
   PowerShell.

## Non-goals

- Perfectly reproducing arbitrary interactive work. Recording is best effort,
  and the reviewed EnvSpec is what counts.
- Live re-mounting into a running Pod. Adding or removing an environment takes
  effect at the next runtime Pod start.
- Automatically upgrading existing Workspaces to a newer revision.
- Recognizers for every toolchain on day one. pixi and proto come first.
  - Each recognizer is a separate small slice.
  - Leave a `TODO:` at the recognizer registry.

## Anti-goals

- Requiring an image for an Environment to work.
- A standalone `enva` binary or image.
- Spec fields that restate derived activation.
- A hand-edited revision counter in a spec.

## Constraints

- **Existing `WorkspaceEnvironment` behavior stays:** Draft, Commit, the
  editor Pod as an execution target, the idle clock, audit, and Windows
  support.
- **enva stays its own Go module and only a library.** `builder.Config` stays
  free of rc types.
- **Capture keeps the isolation from the 2026-12-02 design.**
  - prepare runs as non-root and is the only stage with registry credentials.
  - run executes as root under the device RuntimeClass, and is the only stage
    with build secrets.
  - publish runs as non-root and only reads regular files.
- **The API group is `workspaces.rc.ayaka.io/v1alpha1`.** Removing
  `spec.environmentRef` is allowed in v1alpha1, but the controller, rcctl,
  docs, and samples must migrate in the same change.

## Design

### 1. Recording in edit sessions

The editor Pod (today's `EnvironmentEditorPod`) gets shell integration
through its profile:

| Shell | Mechanism |
| --- | --- |
| bash | `PS0` / `PROMPT_COMMAND` |
| zsh | `preexec` / `precmd` |
| sh | `ENV` |
| PowerShell | the `prompt` function plus a PSReadLine `AddToHistoryHandler` |

- Each command becomes one JSON line in `/run/rc/env/session.jsonl`, sent
  through `rc-kube env record`. A line holds the command text, cwd, exit
  code, and start and end times.
- **Writes are tracked best effort.** When fslayer capture is available
  (Linux), rc-kube snapshots between commands. That produces "wrote / wrote
  nothing" and the touched paths.
  - Otherwise, rc-kube scans the mtimes of the mounted PVCs between commands.
  - Root-filesystem writes are then unknown, and the review marks them `?`.
- **Writes with no replayable command.** An editor such as `vim ~/.bashrc`
  changes a file but leaves no command that could be replayed. Those changed
  files are proposed as `userSpace.files` entries with their content, but only
  for text files up to 64 KiB.
  - Larger files and binary files appear in the review as "not replayable".
  - They then live only in the PVC snapshot or the image.
- **Recognizers** (an enva library interface, one per toolchain) turn a
  command and its writes into a declaration. For example, `pixi add` in a
  directory becomes an `overlays[kind=pixi]` entry with the final
  `pixi.toml`/`pixi.lock`, and `apt-get install` becomes `system.packages`.
  Anything unrecognized is kept verbatim as a `userSpace.setup` step.
- **Review.**
  - `rcctl env commit py` shows the proposed EnvSpec diff.
  - `--edit` opens it in `$EDITOR`. `--yes` accepts the defaults.
  - The accepted EnvSpec is stored with the revision.

### 2. The WorkspaceEnvironment kind

New fields, with existing fields unchanged:

```yaml
spec:
  # existing: os, image, storage, commit, editorIdleTimeout, nodeSelector,
  # tolerations, executionRetention
  scope: Home            # Home (default) or Prefix, see section 4
  envSpec:               # optional: an Environment defined by a script alone
    configMapRef: { name: py-envspec, key: envspec.yaml }
  distribution:          # optional caches beyond the PVC snapshot
    image:
      repository: registry.example.com/envs/py
      pushSecretRef: { name: registry-push }
      caBundleRef: { name: registry-ca, key: ca.crt }
  buildSecretRefs:
    - { id: pip-token, secretName: pip, key: token }
  pathPrepend: [/opt/company/bin]     # adds to derived activation
  shellHooks:
    - name: aliases
      script: |
        alias ll='ls -l'
```

**Revisions:**

- `status.currentRevision` stays controller-assigned. There is no
  `spec.revision`.
- Each revision records three things:
  - `envSpecDigest`, with the EnvSpec stored in an owned ConfigMap per
    revision;
  - `volumeSnapshotName`, the existing PVC;
  - `image`, when capture ran.
- A new revision is created by:
  - a Commit from an edit session;
  - a change to `spec.envSpec` (through `metadata.generation`). The
    controller replays the EnvSpec into a fresh draft PVC, and, when
    `distribution.image` is set on Linux, also captures and pushes.

**Status additions:**

```yaml
status:
  currentRevision: 4
  revisions:              # the latest few; older ones are collected
    - revision: 4
      envSpecRef: { name: py-rev-4 }
      volumeClaimName: py-rev-4
      image: registry.example.com/envs/py@sha256:...   # optional
  activation:             # derived at materialization, plus the spec options
    env: [{ name: CONDA_PREFIX, value: /home/user/proj/.pixi/envs/default }]
    pathPrepend: [/home/user/proj/.pixi/envs/default/bin, /opt/company/bin]
    shellHooks: [{ path: /home/user/.rc/hooks/pixi.sh }, { name: aliases }]
  build: { phase, podName, steps, failedStep }        # the latest replay or capture
```

**Deriving activation:**

- Each toolchain's recognizer knows how to activate its toolchain. For pixi,
  that is `pixi shell-hook` output captured when the toolchain is
  materialized.
- Unrecognized steps add nothing. Their effects live in dotfiles, which the
  shell already reads.

### 3. Running the stages: rc-kube using enva as a library

```
rc-kube env apply   --config <file>   # replay EnvSpec steps (all OSes)
rc-kube env record  ...               # called by shell integration
rc-kube env build prepare|run|publish --config <file>   # optional capture (Linux)
```

- **One config file per run.** `--config` is the JSON encoding of an
  enva-owned struct, rendered by the controller into a ConfigMap. Secrets are
  mounted as files and referenced by path, never inlined.
- **`env apply`** runs where rc-kube already runs: in the editor Pod and in a
  Workspace's first-start init container. On Windows and macOS it runs as the
  Workspace user, and system steps for other OSes are skipped.
- **pixi, proto and the CA bundle** come from a tools-only image,
  `images/env-tools`, mounted read-only. It is needed only by Linux capture
  and by Linux replay of overlay toolchains.
  - Windows and macOS replay install each tool through the tool's own
    installer, recorded as a step.
  - **TODO:** a Windows/macOS tools bundle is deferred until replay there
    needs tools that are not on the base image.
- **The CA fix from #169 carries over:**
  `SSL_CERT_FILE=/opt/rc/tools/ca-certificates.crt`.

### 4. Several environments on a Workspace

```yaml
kind: Workspace
spec:
  environments:
    - name: ubuntu-dev       # scope: Home, at most one; provides image and home
    - name: py               # scope: Prefix
      default: true
    - name: node             # scope: Prefix
```

**Scopes:**

- `Home` is today's model. It provides the runner image and the home. A
  Workspace has at most one.
- `Prefix` keeps all of its writes under `/opt/rc/envs/<name>`.
  - Recognized toolchains are pointed there (for example pixi's
    `--manifest-path` and `envs` dir).
  - At commit, recording warns about any write outside the prefix.
  - A Prefix environment is mounted from:
    - a ReadOnlyMany clone of its snapshot;
    - an ImageVolume, when it has an image (Linux);
    - an emptyDir that `rc-kube env apply` fills at Pod start (replay).
- The controller picks the first path that is available for the Workspace's
  OS and cluster. `status.environments[].materialization` records which path
  it used.

**Pinning:** all entries are pinned at Workspace creation, the way
`sourceEnvironmentRevision` is today.

### 5. Activation and switching per shell

- At Pod start, the Workspace controller renders the pinned activation,
  including the bodies of inline hooks, into the runtime ConfigMap.
- rc-kube writes one `activate`/`deactivate` script per Prefix environment
  under `/run/rc/env/envs/<name>/`: `.sh` for POSIX shells and `.ps1` for
  PowerShell.
- The Home environment is always active.
- The profile stub activates the default, and defines `rc-env activate
  <name>`, `rc-env deactivate`, and `rc-env list`. They are a shell function
  in POSIX shells and a function in PowerShell. They only source the
  generated scripts.
- The saved values go in `RC_ENV_SAVED_<VAR>`, and `RC_ENV_ACTIVE` names the
  active environment.
- Processes started without a shell get the Home environment plus the
  default.

## Delivery as PRs

1. **enva library slices** (already split: utils, encoding/tar, report,
   registry, feature, overlay plugins, builder). Change the overlay mount root
   to `/opt/rc/envs`.
2. **enva recording:** the session line format, the recognizer interface, and
   the pixi and apt recognizers, which turn a session into an EnvSpec diff.
3. **enva apply:** replay an EnvSpec on the current host, gated by OS. Add
   the `builder.Config` JSON.
4. **rc-kube:** `env apply`, `env record`, and `env build *`, plus the shell
   integration for the editor Pod.
5. **API:** the new `WorkspaceEnvironment` fields, `Workspace.spec.environments`
   (removing `environmentRef`), and `docs/TERMS_AND_CONCEPTS.md` (drop
   Workspace Setup*).
6. **The Environment controller:** revisions holding the EnvSpec,
   snapshot, and image; `envSpec`-only replay; optional capture.
7. **The Workspace controller:** multiple environments, choosing a
   materialization path, pinning.
8. **rc-kube activation scripts and `rc-env`.**
9. **rcctl:** the `env commit` review, `--edit`, and `workspace create --env
   ... --default-env ...`.
10. **`images/env-tools`.**

Then close #168, #169, #170, #171, and #172. lobe-iaas #25–#29 and
lobehub-cloud #2957 follow the new API.

## Decided by the owner

- enva is a library, and stages run as `rc-kube` subcommands driven by one
  config file.
- Activation is derived and stored in status. The spec only adds
  `pathPrepend` and `shellHooks`.
- Switching is per shell, like `conda activate`.
- The script (EnvSpec) is the Environment.
  - Execution happens on PVCs and mounts.
  - Recording, filesystem capture, and OCI images are optional layers.
  - It works on every platform by replay.
- The worked example above is the agreed behavior.

## Left to the builder (my calls)

- The kind name stays `WorkspaceEnvironment`, and `environmentRef` is replaced
  outright.
- `scope: Home | Prefix` is an explicit field, so the webhook can check it at
  admission.
- Recording falls back to `userSpace.files` for text files up to 64 KiB.
- Commit's default review drops commands that failed or wrote nothing.
- There is no separate build kind. Status shows only the latest build.
- **Cross-OS replay needs a gate on each step.** Today `EnvSpec.platform.os` is
  a single value.
  - Add an optional `os` to `LifecycleStep`, and let `platform.os` be omitted
    to mean any OS.
  - `system` stays tied to its package manager's OS.
- **REVIEW:** the existing `envspec.ActivationSpec` (`env`, `jupyterPath`,
  `shellHookPath`) duplicates derived activation. Shrink it to `pathPrepend`
  and `shellHooks` in the API slice.
- **How a commit carries the reviewed EnvSpec.** The controller cannot read
  a PVC's files, so the reviewed result travels through the API.
  - rcctl runs `rc-kube env propose` in the editor Pod, shows the review, and
    writes the accepted EnvSpec and its derived activation to the ConfigMap
    `<env>-pending-commit`. It then increments `spec.commit`.
  - While promoting the draft, the controller copies that ConfigMap into an
    owned, immutable `<env>-rev-<n>`, records the digest, and records the
    activation, including inline hook bodies. It then deletes the pending
    ConfigMap.
  - A commit with no pending ConfigMap inherits the previous revision's EnvSpec.
- **Garbage collection never removes a pinned revision.** The controller looks
  up pinned revisions through an index on `spec.environments[].name` across
  Workspaces. Unpinned revisions beyond the newest 3 are collected.
- **Prefix environments.**
  - A Prefix environment edits and replays on its own `spec.image`.
  - The webhook requires its `os` to match the Workspace, and its
    `envSpec.platform` (arch, libc) to be compatible with the Workspace's
    Home image, when the Home image declares one.
  - A Workspace with only Prefix environments is allowed. It keeps using
    `spec.image` and `spec.storage`.
- **The replay fallback for a Prefix environment persists.** It runs once into
  a small per-Workspace PVC, and a marker file records that it has run. It is
  not an emptyDir refilled on every start.
- **Removing `environmentRef` is safe for existing Workspaces.**
  `environmentRef` only matters at creation, and the clone it produced stays
  recorded in `status.sourceEnvironmentRevision`. The API PR converts
  `environmentRef` in samples and in the lobe-iaas and lobehub-cloud manifests
  to a single-entry `environments` list.
- **TODO:** Darwin has no editor Pod today, so recording and editing on Darwin
  are deferred until a Darwin editor Pod exists. Replay still covers Darwin.
- **Toolchain paths.** Toolchains in a Home environment stay wherever they
  were recorded (for example `~/proj`). Only Prefix environments use
  `/opt/rc/envs/<name>`, which becomes the new default overlay root.
- **Where `system` changes live for a cloned Home environment.**
  - On Linux, a Home environment with a `system` part should set
    `distribution.image`. Edits and builds then capture the root-filesystem
    diff into the image, and Workspaces use that image as their base.
  - Without an image, the Workspace falls back to replaying `system` in a
    root init container on every Pod start, and the Environment reports a
    `SystemReplayOnStart` warning condition.
  - macOS and Windows replay `system` steps that are gated to their OS. If
    fs diff turns out to work there (see [fslayer capture on macOS and Windows](2026-12-04-fslayer-macos-windows-evidence.md): it works when scoped to declared prefixes), capture becomes
    an option on those platforms too.
