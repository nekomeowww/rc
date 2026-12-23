# Workspace Environments

A Workspace Environment is a reusable setup for Workspaces: the tools,
dotfiles, and language runtimes you want every new Workspace to start with.
This guide explains how environments work, walks through three common setups
end to end, and ends with a reference for every field of the EnvSpec, the file
that defines an environment.

The examples use the namespace `development`, the StorageClass
`csi-hostpath-sc`, and the runner image `ghcr.io/nekomeowww/rc/runner:<version>`.
Replace them with your own. Use the runner image of the rc release that your
controller runs (see [Runner images](connect/rcctl.md#runner-images)).

## Concepts

### The EnvSpec is the environment

An environment is described by a script, the EnvSpec, much as a Dockerfile
describes an image. An EnvSpec lists what to install and in which order:

- system packages and root-level steps;
- toolchain declarations, such as a pixi project, a proto tool list, or mise
  tools;
- files to write into the home;
- shell steps to run as the Workspace user;
- variables and `PATH` entries that shells get when the environment is
  active.

Everything else is a cache of that script. Each environment revision keeps a
copy of a volume (a PVC) and, optionally, an OCI image. Workspaces use those
caches because cloning a volume is faster than running the script again, but
the EnvSpec is what counts. You can read it, review it, change it, and build
it again.

There are two ways to make a new revision:

- **Build:** you write an EnvSpec file, and `rcctl env build` runs it in a
  build Pod on blank storage.
- **Edit and commit:** you open a shell in a draft with `rcctl env edit`, set
  things up by hand, and `rcctl env commit` turns the files you changed into
  an EnvSpec, shows it to you for review, and saves the draft as the next
  revision.

### Edit sessions propose from the files you changed

When the editor Pod of `rcctl env edit` starts, rc-kube takes a snapshot of
the files it tracks: the home, and for a Prefix environment also its
directory (see [Home and Prefix environments](#home-and-prefix-environments)).
Shell histories, `~/.cache`, and rc's own `~/.rc` are never tracked.
`rcctl env commit` compares the draft with that snapshot and proposes an
EnvSpec from the files that changed. The commands you typed are not recorded,
so it does not matter which shell or image you use. `rcctl env exec` changes
the draft in the same way. Windows edit sessions are not snapshotted yet.

The proposal is built in three steps:

1. **Changed manifests become declarations.** rc runs the same toolchain
   detection that it uses for repositories on every directory with a changed
   file. When a manifest it recognizes changed, the manifest becomes a
   declaration:
   - `pixi.toml` (with `pixi.lock`) and `.prototools` inside a Prefix
     environment become a `pixi` or `proto` overlay. Files the toolchain
     installed into a hidden directory next to them, such as `.pixi/`, are
     marked as rebuilt, because a build installs them again from the
     manifest. Other files it installed, such as proto's `tools/`, are listed
     as only in the snapshot. In a Home environment, such a
     project is kept as plain files, with a warning, because only Prefix
     environments can hold overlays.
   - Tool manager files, such as `mise.toml` or `.tool-versions`, set
     `userSpace.toolManager` and `userSpace.tools`, and are kept as files.
     Builds install them with `mise` (into `~/.local/share/mise` in a Home
     environment or `<prefix>/.tools` in a Prefix environment) and derive
     their activation automatically (see [`userSpace`](#userspace)).
2. **Small text files are kept.** Any other changed text file up to 64 KiB
   under `~/` or `/workspace/` becomes a `userSpace.files` entry with its
   content and mode.
3. **The rest stays only in the snapshot.** Binary files, larger files,
   deleted files, and files elsewhere are listed as only in the snapshot or
   image. The revision's volume still has them, so Workspaces cloned from it
   have them too. A build from the EnvSpec, on blank storage, does not.

Changes outside the tracked directories are not seen at all. This includes
packages installed into the root filesystem with `sudo apt-get install`. To
keep them, add them to `system.packages` with `rcctl env commit --edit` or in
an EnvSpec file (see [System packages](#system-packages)).

The review lists the declarations first, then every changed file with a mark:

| Mark | Meaning |
| --- | --- |
| `✓` | Kept: a manifest that declares something, a file kept as `userSpace.files`, or files a declared overlay installs, which a build installs again. |
| `✗` | Left out of the EnvSpec. The note says why, such as `(binary, only in the snapshot or image)`. |

Lines that start with `!` are warnings, such as a project that needs a
Prefix environment, or system changes without an image. The tracked
directories hold at most 250,000 paths. With more, a commit cannot tell
what changed and fails. The review lists at most 1,000 changed files.

### Revisions and pinning

Every build or commit makes a new revision with a number that only goes up.
The controller assigns these numbers. Each revision stores:

- its EnvSpec, in a ConfigMap named `<env>-rev-<n>`;
- its activation: the variables, `PATH` entries, and shell hooks that a shell
  gets when the environment is active;
- its volume and, when the environment captures images, its image.

A Workspace pins the current revision of each of its environments when it
first uses them. Later revisions do not change existing Workspaces. Revisions
that no Workspace pins are deleted, except for the newest three.

To move a Workspace to a newer revision, create a new Workspace. There is no
upgrade in place yet. Keep these points in mind:

- A Home environment is cloned into the Workspace's home, so a new Workspace
  starts from the new revision's home. Anything the old Workspace changed in
  its home is not carried over.
- Removing a Prefix environment from a Workspace and adding it back does not
  pick up a newer revision. The Workspace keeps the volume it made for that
  environment.
- Adding a different environment to an existing Workspace's
  `spec.environments` pins that environment's current revision. The change
  takes effect at the next runtime Pod start.

`rcctl workspace get` lists the pinned revisions under `Pinned environments`,
for example `dev@2 (Clone), py@3 (Clone)`. When a Home environment
has a newer revision, the Workspace's `Outdated` condition is `True` with
reason `EnvironmentAdvanced`.

### Home and Prefix environments

An environment's `spec.scope` is set when you create it and cannot be changed.

| | Home | Prefix |
| --- | --- | --- |
| Provides | the Workspace's runner image and home volume | one directory, `/opt/rc/envs/<name>` |
| Per Workspace | at most one | any number |
| Active | always | when it is the default, or inside `enva shell <name>` / `enva run <name>` |
| Writable in the Workspace | yes, the home is the Workspace's own copy | no, it is mounted read-only |
| Edit sessions write to | the home | `/opt/rc/envs/<name>`. The home is a scratch directory that is thrown away. |

`RC_ENV_PREFIX` holds the directory of a Prefix environment
(`/opt/rc/envs/<name>`). It is set in its edit sessions, in its builds and
replays, and in shells where it is active. In a Prefix environment, install
into that directory. Anything written to the home is lost. A Prefix build that leaves
the directory empty fails with reason `EmptyPrefix`, and `rcctl env commit`
refuses to commit an empty one.

A Workspace can mix them: one Home environment for your dotfiles and shell
setup, and one Prefix environment per toolchain. A Workspace with only Prefix
environments uses its own `--image` and `--storage-class`.

`rcctl env create` makes Home environments. At this revision it has no
`--scope` flag, so create a Prefix environment with `kubectl` (see
[Walkthrough 1](#walkthrough-1-a-reusable-python-312-environment)).

### Activation and switching per shell

Activation is what a shell gets from an environment. rc works it out when the
revision is made:

- `userSpace.tools` (installed with `mise`) and overlays (`pixi`, `proto`,
  `mise`) add their own variables and `PATH` entries, for example from
  `pixi shell-hook` or `mise env --json`;
- the EnvSpec's `runtime` adds variables, `PATH` entries, and a shell hook;
- the environment's `spec.pathPrepend` and `spec.shellHooks` come last.

Plain setup steps add nothing to activation. What they change lives in your
dotfiles, which your shell reads anyway. Changing only `spec.pathPrepend` or
`spec.shellHooks` makes a new revision with the same volume and new
activation. Nothing is run again.

In a Workspace, the Home environment is always active. A new shell also
activates the default Prefix environment. Processes started without a shell,
such as `rcctl exec dev -- python3 script.py`, get the Home environment and
the default as well. To inspect, enter, or run commands in another mounted
Prefix environment, use `enva`:

```sh
enva list                          # every Prefix environment; * marks active ones (--json for scripts)
enva status                        # active, default, and mounted environments (--json for scripts)
enva shell node                    # start a subshell with node active (exit or Ctrl-D to leave)
enva shell py,node                 # stack multiple environments (later names layer on top)
enva run node -- npm --version     # run a single command in node without changing the current shell
enva env node                      # print POSIX export/unset statements (use with eval "$(enva env node)")
enva env node --shell fish         # fish syntax (also supports --shell pwsh and --json)
```

`enva` is installed alongside `rc-kube` on `PATH`, so it works in any shell
(including `bash`, `zsh`, `sh`, `fish`, and PowerShell) as well as in
non-interactive `rcctl exec` commands without requiring shell function
injection.

On shell startup, `/run/rc/env/profile.sh` (and `C:\run\rc\env\profile.ps1` on
Windows) restores `PATH` after login shell resets and runs the Home and active
environment's shell hooks:

- `sh` reads it through `ENV`, which rc-kube sets.
- `bash` reads it when the image's startup files source it. The rc runner
  image does this from `/etc/profile.d/zz-rc-env.sh` and `/etc/bash.bashrc`.
  With another image, add `. /run/rc/env/profile.sh` to its startup files or
  to your `~/.bashrc`.
- `zsh` users add the same line to `~/.zshrc`.
- In PowerShell on Windows, dot-source `C:\run\rc\env\profile.ps1`.

### What is and is not isolated

Environments are not containers inside the Workspace. They change what your
shell finds first, and nothing else:

- Activation puts directories in front of `PATH` and sets variables. Tools
  from the runner image stay visible behind them. For example, the rc runner
  image ships Node.js and Python 3, so when no Prefix environment overrides
  them (or after exiting an `enva shell`), `node` and `python3` fall back to
  the image's.
- Every Prefix environment of a Workspace is mounted all the time. Only
  activation changes, so a program can still use another environment by its
  full path.
- Every process of a Workspace shares the home, `/workspace`, and the network.
- A Prefix environment cannot change the system. Its `system` part never
  reaches a Workspace.

## Walkthrough 1: a reusable Python 3.12 environment

Goal: an environment with Python 3.12, NumPy, and pandas that any Workspace
can use, defined by a file you can keep in Git.

The environment uses a pixi overlay. An overlay is installed under
`/opt/rc/envs`, so this environment is a Prefix environment. A Home
environment rejects overlays with reason `OverlaysNeedPrefix` (see
[overlays](#overlays)).

1. Create the environment. Without an EnvSpec, it starts with a blank
   revision 1 that you could open with `rcctl env edit`:

   ```yaml
   # py.yaml
   apiVersion: workspaces.rc.ayaka.io/v1alpha1
   kind: WorkspaceEnvironment
   metadata:
     name: py
     namespace: development
   spec:
     scope: Prefix
     image: ghcr.io/nekomeowww/rc/runner:<version>
     storage:
       storageClassName: csi-hostpath-sc
       size: 10Gi
   ```

   ```sh
   kubectl apply -f py.yaml
   ```

2. Write the EnvSpec:

   ```yaml
   # py.envspec.yaml
   schemaVersion: envspec/v1
   platform:
     arch: amd64
   base:
     image: ghcr.io/nekomeowww/rc/runner:<version>
   overlays:
     - name: python
       kind: pixi
       files:
         pixi.toml: |
           [workspace]
           name = "py"
           channels = ["conda-forge"]
           platforms = ["linux-64", "linux-aarch64"]

           [dependencies]
           python = "3.12.*"
           numpy = "*"
           pandas = "*"
   ```

   This file has no `pixi.lock`, so every build resolves the newest matching
   versions. For builds that always give the same versions, run
   `pixi lock` locally and add the lockfile under `files` as `pixi.lock`. Then
   builds install with `--locked`.

3. Build it and wait:

   ```sh
   rcctl -n development env build py --file py.envspec.yaml --wait
   ```

   `env build` stores the file in the ConfigMap `py-envspec`, points
   `spec.envSpec` at it, and prints each step as it finishes, ending with a
   line such as `Built revision 2 of py`. The build installs the overlay at
   `/opt/rc/envs/py/python` and records its activation: the pixi
   environment's `bin` directory on `PATH`, plus variables such as
   `CONDA_PREFIX`. Once `spec.envSpec` is set, the environment is not
   `Ready` until its first build succeeds: `Ready` shows reason
   `AwaitingBuild` while it runs, or the reason the build failed, so no
   Workspace can use the blank revision by mistake. If the build fails, read
   the logs of the build Pod. It is kept until the next build:

   ```sh
   rcctl -n development env logs py
   ```

4. Use it in a Workspace as the default environment:

   ```sh
   rcctl -n development workspace create ds \
     --env py --default-env py \
     --image ghcr.io/nekomeowww/rc/runner:<version> \
     --storage-class csi-hostpath-sc

   rcctl -n development exec ds -- python -c 'import sys, numpy, pandas; print(sys.version)'
   ```

To change the environment, edit `py.envspec.yaml` and run `env build` again.
The controller builds only when the file's content changes. `ds` stays on
revision 2. Workspaces you create afterwards get the new revision. If that
rebuild fails, revision 2 stays current and the environment stays `Ready`, so
new Workspaces keep getting it. Only the `Built` condition reports the
failure.

You can also make the same environment by hand. In `rcctl env edit py`, run
`pixi init` and `pixi add python=3.12 numpy pandas` in `$RC_ENV_PREFIX`, with
a pixi you installed. The commit then declares a pixi overlay from the
`pixi.toml` and `pixi.lock` you made.

## Walkthrough 2: capture an interactive setup

Goal: set up a Home environment by hand, with your dotfiles and a tool
downloaded into `~/.local/bin`, and keep it as a reviewable EnvSpec.

1. Create a Home environment and open a shell in its draft:

   ```sh
   rcctl -n development env create dev \
     --image ghcr.io/nekomeowww/rc/runner:<version> \
     --storage-class csi-hostpath-sc

   rcctl -n development env edit dev
   ```

2. Set things up as you would on a new machine, then exit the shell:

   ```sh
   curl -fsSL -o ~/.bashrc https://example.com/dotfiles/bashrc
   vim ~/.gitconfig
   mkdir -p ~/.local/bin && curl -fsSL -o ~/.local/bin/tool https://example.com/tool/releases/v1.2.3/tool-linux-amd64 && chmod +x ~/.local/bin/tool
   exit
   ```

3. Review the proposal without committing:

   ```sh
   rcctl -n development env commit dev --dry-run
   ```

   The review looks like this:

   ```text
     Changed files:
     ✓ ~/.bashrc   → kept as file
     ✓ ~/.gitconfig   → kept as file
     ✗ ~/.local/bin/tool                       (binary, only in the snapshot or image)
   ```

   Your dotfiles are text, so they are kept as `userSpace.files`. The tool is
   a binary. It is in this revision's volume, so Workspaces cloned from
   revision 2 have it, but a build from the EnvSpec would not recreate it.

   After the review, `--dry-run` prints the proposed EnvSpec:

   ```yaml
   schemaVersion: envspec/v1
   platform:
       arch: amd64
   base:
       image: ghcr.io/nekomeowww/rc/runner:<version>
   userSpace:
       files:
           - path: ~/.bashrc
             content: |
               export EDITOR=vim
               alias ll='ls -l'
             mode: "0644"
             overwrite: true
           - path: ~/.gitconfig
             content: |
               [user]
                   name = Example User
                   email = user@example.com
             mode: "0644"
             overwrite: true
   ```

   Inline files are stored in ConfigMaps, which are not secret. Do not commit
   files that hold tokens. Remove them in the next step.

4. Commit. `--edit` opens the proposed EnvSpec in `$EDITOR` first. Add a setup
   step that downloads the tool, so a build can recreate it too:

   ```sh
   rcctl -n development env commit dev --edit
   ```

   ```yaml
   userSpace:
       setup:
           - name: tool
             run: mkdir -p ~/.local/bin && curl -fsSL -o ~/.local/bin/tool https://example.com/tool/releases/v1.2.3/tool-linux-amd64 && chmod +x ~/.local/bin/tool
   ```

   After you confirm, the output ends with `Committed revision 2 of dev`. The
   accepted EnvSpec is written to the ConfigMap `dev-envspec`, and
   `spec.envSpec` points at it. A later edit session proposes changes on top
   of it, and `env build dev --file ...` would rebuild the environment from it
   on blank storage.

5. Create Workspaces from it:

   ```sh
   rcctl -n development workspace create mine --env dev
   ```

To change the environment later, run `env edit dev` again. The draft starts
from the current revision, and the next commit makes revision 3. `mine` stays
on revision 2.

### System packages

Packages installed into the root filesystem, for example with
`sudo apt-get install -y jq`, are not tracked, so a commit does not propose
them. A volume does not hold the root filesystem either. To keep system
packages in a Home environment on Linux:

1. Set `spec.distribution.image` on the environment, so rc can capture the
   system part into an image (see
   [distribution.image and capture](#distributionimage-and-capture)).
2. Add the packages to `system.packages`, with `rcctl env commit --edit` or in
   an EnvSpec file that you build:

   ```yaml
   system:
       packageManager: apt
       packages:
           - jq
   ```

A commit or build whose EnvSpec changes the system then captures the system
part into an image first, and the revision records it. Without
`spec.distribution.image`, the review warns, the environment's
`SystemChangesNeedImage` condition is `True`, and Linux Workspaces refuse the
revision with reason `SystemReplayUnavailable`. A Prefix environment never
applies a `system` part.

## Walkthrough 3: Node.js and Python in one Workspace

Goal: one Workspace with a Python environment and a Node.js environment.
Shells start with Python, and you switch to Node.js when you need it.

1. Create the `py` environment from [Walkthrough 1](#walkthrough-1-a-reusable-python-312-environment).

2. Create a `node` Prefix environment, as in step 1 of Walkthrough 1 with the
   name `node`, and build it from a proto overlay:

   ```yaml
   # node.envspec.yaml
   schemaVersion: envspec/v1
   platform:
     arch: amd64
   base:
     image: ghcr.io/nekomeowww/rc/runner:<version>
   overlays:
     - name: node
       kind: proto
       files:
         .prototools: |
           node = "22.12.0"
   runtime:
     env:
       NODE_ENV:
         type: literal
         value: development
   ```

   ```sh
   rcctl -n development env build node --file node.envspec.yaml --wait
   ```

   The overlay installs Node.js under `/opt/rc/envs/node/node`. The
   activation puts its `bin` directories on `PATH` and sets `PROTO_HOME` and
   `NODE_ENV`.

3. Create a Workspace with both, Python as the default. You can add your Home
   environment from Walkthrough 2 with another `--env dev`:

   ```sh
   rcctl -n development workspace create polyglot \
     --env py --env node --default-env py \
     --image ghcr.io/nekomeowww/rc/runner:<version> \
     --storage-class csi-hostpath-sc
   ```

4. Switch in a shell:

   ```sh
   rcctl -n development exec -it polyglot -- bash
   ```

   ```sh
   enva list              # "* py" and "  node"
   python --version       # Python 3.12.x from py
   enva shell node        # enter a subshell with node active
   node --version         # v22.12.0 from node
   echo "$RC_ENV_PREFIX"  # /opt/rc/envs/node
   exit                   # leave the node subshell, back to py
   ```

   A command started without a shell runs with `py` active. To run one with
   `node`, use `enva run`:

   ```sh
   rcctl -n development exec polyglot -- enva run node -- npm --version
   ```

You can also fill a Prefix environment by hand. Create another Prefix
environment, say `node-manual`, open `rcctl env edit node-manual`, and
install into `$RC_ENV_PREFIX`:

```sh
curl -fsSL https://nodejs.org/dist/v22.12.0/node-v22.12.0-linux-x64.tar.xz | tar -xJ -C "$RC_ENV_PREFIX" --strip-components=1
```

No manifest declares these files, so `rcctl env commit node-manual` lists
them as only in the snapshot. Workspaces get them from the revision's volume,
but they add nothing to activation. Add their directory yourself:

```sh
kubectl -n development patch workspaceenvironment node-manual --type merge \
  -p '{"spec":{"pathPrepend":["/opt/rc/envs/node-manual/bin"]}}'
```

This makes a new revision with the same volume and new activation. A manifest
written into `$RC_ENV_PREFIX`, such as a `.prototools` or a pixi project, is
declared as an overlay instead. Files the toolchain installs into a hidden
directory next to it, such as `.pixi/`, are marked as rebuilt by the replay.
Other files it installs, such as proto's `tools/`, are listed as only in the
snapshot.

## Inspecting environments

At this revision, `rcctl env` has no `list`, `get`, or `show` commands. Use
`kubectl`:

```sh
kubectl -n development get workspaceenvironments               # scope, revision, image
kubectl -n development get workspaceenvironment py -o yaml     # status.revisions, status.activation, status.build, conditions
kubectl -n development get configmap py-rev-2 -o jsonpath='{.data.envspec\.yaml}'   # the EnvSpec of revision 2
```

The conditions of a WorkspaceEnvironment tell you what went wrong:

- `Ready`: the current revision can be used by Workspaces. An environment
  with `spec.envSpec` is not `Ready` until its first build succeeds (reason
  `AwaitingBuild`, or the reason the build failed). After that, a failed
  rebuild leaves `Ready` `True`: the last good revision stays usable.
- `Built`: the latest build of `spec.envSpec`, including a failed rebuild
  that `Ready` does not show. When it is `False`, the reason
  is one of `Building`, `BuildFailed`, `InvalidEnvSpec`, `EnvSpecNotFound`,
  `UnsupportedEnvSpecFields`, `UnsupportedRuntime`, `OverlaysNeedPrefix`,
  `OverlayOutsidePrefix`, or `EmptyPrefix`.
- `RuntimeResolved`, `RevisionReady`, and `StorageReady`: the parts of
  `Ready`. `Ready` copies the reason of the first of them that is `False`.
- `Committed`: the latest `rcctl env commit`. A rejected commit reports
  `NoDraft`, `ActiveProcesses`, `DraftMissing`, `InvalidPendingCommit`,
  `UnsupportedEnvSpecFields`, `UnsupportedRuntime`, `OverlaysNeedPrefix`, or
  `EnvSpecConflict`. A commit that captures the system part reports
  `CapturingSystem`, or `CaptureFailed` (commit again to retry).
- `DraftReady`: the draft volume and the editor Pod of `rcctl env edit`.
- `SystemChangesNeedImage`: the current revision of a Linux Home environment
  changes the system without an image, so Workspaces refuse it; see
  [System packages](#system-packages).

## EnvSpec reference

An EnvSpec is YAML or JSON. Unknown fields are rejected. This reference
describes the `envspec/v1` schema, defined by the `envspec.EnvSpec` type in
`enva/pkg/envspec`.

rc uses an EnvSpec in three ways. Not every field is used by each of them:

- **Build**: `rcctl env build`, or any change to the ConfigMap that
  `spec.envSpec` names. A build Pod runs the EnvSpec on blank storage, as the
  Workspace user, in the environment's image. It never runs `system`.
- **Capture**: on a Linux environment with `spec.distribution.image`, a build,
  and a commit whose EnvSpec changes the system, first run `system` as root
  and push the result as an image.
- **Commit**: `rcctl env commit`. Apart from a capture, nothing is run. The
  draft's volume becomes the revision, and the EnvSpec documents it. Only
  `runtime` and the installed overlays affect the revision, through
  activation.

Builds and commits both reject an EnvSpec that sets a field rc does not
apply, with reason `UnsupportedEnvSpecFields`, before anything runs. They also
reject overlays in a Home environment (`OverlaysNeedPrefix`) and runtime
values that activation cannot honor (`UnsupportedRuntime`).

Workspaces also run the user part of a Prefix environment's EnvSpec when the
pinned revision has neither a volume nor an image. Revisions made by builds
and commits have a volume, so this is rare. Such a run sets `RC_ENV_PREFIX`,
but cannot read `spec.buildSecretRefs`.

### Summary

| Field | Build | Capture | Commit | Activation |
| --- | --- | --- | --- | --- |
| `schemaVersion` | validated | validated | validated | — |
| `platform.os` | ignored; `spec.os` decides | ignored | kept; omitted by a first commit | — |
| `platform.arch` | ignored | image platform | kept; a first commit uses the editor's | — |
| `platform.libc`, `platform.cudaDriverMin` | rejected | rejected | rejected | — |
| `base` | ignored; the environment's image runs | `base.image` is the base of the image | kept; a first commit uses the editor's image | — |
| `system` | not run | run as root, kept in the image | captured with `distribution.image`; never proposed from files | — |
| `overlays` (pixi, proto, mise) in a Prefix environment | installed | not run | pixi and proto declared from changed manifests | derived |
| `overlays` in a Home environment | rejected | rejected | rejected | — |
| `overlays` of kind oci, weights, or nix; `overlays[].default` | rejected | rejected | rejected | — |
| `userSpace.files` | written | not run | proposed from changed text files | — |
| `userSpace.setup` | run | not run | only what you add with `--edit` | — |
| `userSpace.toolManager` (`auto`, `mise`), `userSpace.tools` | installed with `mise` | not run | proposed from tool manager files | derived |
| `userSpace.toolManager: proto` | rejected | rejected | rejected | — |
| `userSpace.dotfiles`, `userSpace.maintenance` | rejected | rejected | rejected | — |
| `runtime.env`, `pathPrepend`, `shellHook` | — | — | — | applied |
| `runtime.workdir`, a secret `runtime.env` value | rejected | rejected | rejected | — |

"Not run" means the field is accepted and has no effect on that path.

### A complete example

This example shows every section, but no single environment can use all of
them: the `system` part applies only to a Home environment with capture, and
overlays need a Prefix environment, as the sections below explain.

```yaml
schemaVersion: envspec/v1
platform:
  os: linux
  arch: amd64
base:
  image: ghcr.io/nekomeowww/rc/runner:<version>
system:
  packageManager: apt
  packages:
    - jq
    - ripgrep
  layers:
    - name: github-cli
      feature:
        ref: ghcr.io/devcontainers/features/github-cli:1
        with:
          installDirectlyFromGitHubRelease: true
    - name: company-ca
      run: update-ca-certificates
overlays:
  - name: python
    kind: pixi
    envName: default
    files:
      pixi.toml: |
        [workspace]
        name = "py"
        channels = ["conda-forge"]
        platforms = ["linux-64"]

        [dependencies]
        python = "3.12.*"
userSpace:
  files:
    - path: ~/.config/pip/pip.conf
      content: |
        [global]
        index-url = https://pypi.example.com/simple
      mode: "0644"
  setup:
    - name: install-uv
      run: curl -LsSf https://astral.sh/uv/install.sh | sh
      timeout: 5m
    - name: private-index-token
      run: printf '%s' "$PIP_TOKEN" > ~/.config/pip/token
      env:
        PIP_TOKEN:
          type: secret
          value: pip-token
    - name: windows-only
      os: windows
      run: echo "runs only when the environment is for Windows"
runtime:
  env:
    PIP_CONFIG_FILE:
      type: literal
      value: /home/agent/.config/pip/pip.conf
  pathPrepend:
    - /home/agent/.local/bin
  shellHook: |
    alias ll='ls -l'
```

### `schemaVersion`

String, required. Must be `envspec/v1`.

### `platform`

| Field | Type | Meaning |
| --- | --- | --- |
| `os` | `linux`, `windows`, or `darwin`; optional | The OS the EnvSpec is for. Omit it to mean any OS. |
| `arch` | `amd64` or `arm64`; required | The CPU architecture. |
| `libc` | string | A libc constraint, such as `glibc`. Rejected at this revision. |
| `cudaDriverMin` | string | The lowest CUDA driver version required. Rejected at this revision. |

Builds use the WorkspaceEnvironment's `spec.os`, not `platform.os`, and do not
check `arch` against the nodes. Capture uses `arch` as the platform of the
image it pushes. Nothing checks `libc` or `cudaDriverMin` yet, so an EnvSpec
that sets either is rejected with reason `UnsupportedEnvSpecFields`. A first
commit omits `os` and sets `arch` to the editor Pod's architecture.

### `base`

Exactly one of:

| Field | Type | Meaning |
| --- | --- | --- |
| `image` | string | An OCI image reference, such as `ghcr.io/nekomeowww/rc/runner:<version>`. |
| `preset` | string | A named base from a preset catalog. |

Builds run in the WorkspaceEnvironment's image (`spec.image`, or the
controller's runner image when it is empty) and ignore `base`. Capture
appends its layer to `base.image`, so set it to the same image. rc has no
preset catalog yet, so a capture with `base.preset` fails. A commit without
an earlier EnvSpec sets `base.image` to the editor's image.

### `system`

Changes to the root filesystem, run as root. Builds never run them, because
the volume of a revision does not hold the root filesystem. Only capture runs
them, on Linux with `spec.distribution.image`, and Workspaces then use the
captured image as their runner image. A Prefix environment's `system` part is
not applied anywhere. Edit sessions do not track the root filesystem, so a
commit never proposes a `system` part: add one with `--edit` or in an EnvSpec
file.

| Field | Type | Meaning |
| --- | --- | --- |
| `packageManager` | `auto`, `apt`, `apk`, `dnf`, or `pacman`; optional | The package manager for `packages`. `auto` (or omitted) uses the first one found in the image. All of them are Linux package managers. |
| `packages` | list of strings | Packages to install, before the layers. |
| `layers` | list of layers | Ordered root steps, after the packages. |
| `env` | map of [values](#values) | Variables for the package install and every layer. They are not part of activation. |

Each entry of `layers` sets exactly one of `feature` and `run`:

| Field | Type | Meaning |
| --- | --- | --- |
| `name` | string, optional | The step name in build status and logs. |
| `feature.ref` | string, required with `feature` | A Dev Container Feature in an OCI registry, such as `ghcr.io/devcontainers/features/github-cli:1`. |
| `feature.with` | map of string, boolean, or integer | The Feature's options. Floating-point numbers are rejected. |
| `run` | string | A shell script. |
| `env` | map of [values](#values) | Variables for this layer, on top of `system.env`. |

On Linux, a Workspace refuses a Home revision whose EnvSpec has `packages` or
`layers` but no captured image (reason `SystemReplayUnavailable`). The
environment's `SystemChangesNeedImage` condition is `True` for such a
revision.

#### `distribution.image` and capture

`spec.distribution.image` is a WorkspaceEnvironment field, not an EnvSpec
field. With it set on a Linux environment, every build also captures the
EnvSpec's `system` part as an OCI layer on top of `base.image`, and pushes it.
So does a commit whose EnvSpec changes the system:

```yaml
spec:
  distribution:
    image:
      repository: registry.example.com/envs/dev
      pushSecretRef:
        name: registry-push   # a kubernetes.io/dockerconfigjson Secret
```

The commit's revision becomes current once its capture succeeds.
`Committed` reports `CapturingSystem` while it runs. The image's digest is
recorded in the revision. A Workspace with that Home revision uses the image
as its runner image.

### `overlays`

Toolchains that are installed into their own directory and activated from
there. Each entry:

| Field | Type | Meaning |
| --- | --- | --- |
| `name` | string, required | 1 to 63 characters: lowercase letters, digits, `.`, `_`, `-`, starting with a letter or digit. Unique within the EnvSpec. |
| `kind` | `pixi`, `proto`, or `mise`; required | How the overlay is produced. The schema also has `nix`, `oci`, and `weights`, which are rejected at this revision. |
| `files` | map of relative path to content | The inputs of `pixi` (`pixi.toml`, required; `pixi.lock`, optional), `proto` (`.prototools`, required), and `mise` (`mise.toml`, `.tool-versions`, or both; at least one required). At most 192 KiB per overlay. |
| `lockPath` | string, optional | For `pixi`, the name of the lockfile among `files`, `pixi.lock` by default. |
| `envName` | string, optional | For `pixi`, the pixi environment to install and activate, `default` by default. |
| `ref` | string | For `oci` and `weights`, the image to mount. Required for those kinds, and not allowed with `files`. |
| `mountPath` | absolute path, optional | Where the overlay is installed. It must not be `/`, `/opt`, or inside a system directory such as `/usr` or `/home`. |
| `default` | boolean | Rejected at this revision: a Workspace names its default environment instead. |

How each path uses overlays:

- **Prefix environments only.** A build or commit of a Home environment with
  overlays is rejected with reason `OverlaysNeedPrefix`: overlays install
  under `/opt/rc/envs`, outside the home volume.
- **Build:** `pixi`, `proto`, and `mise` overlays are installed under
  `/opt/rc/envs/<env>/<overlay>`, or at `mountPath` when it is inside
  `/opt/rc/envs/<env>`. A `mountPath` outside it fails with reason
  `OverlayOutsidePrefix`. `pixi` runs `pixi install`, with `--locked` when the
  lockfile is present. `proto` runs `proto install` with `PROTO_HOME` set to
  the overlay's directory. `mise` runs `mise install` from the overlay's
  `mise.toml` and `.tool-versions` with `MISE_DATA_DIR` set to the overlay's
  directory. On Linux, the tools come from the `env-tools` image mounted at
  `/opt/rc/env-tools`.
- **Capture** does not install overlays.
- **Commit:** a changed `pixi.toml` or `.prototools` inside the environment's
  directory becomes an overlay named after its directory, with `mountPath`
  set to that directory and the manifest (and `pixi.lock`) as `files`. Its
  activation is read from what the session installed there.
- **Activation:** derived from each installed overlay. `pixi` uses
  `pixi shell-hook` (the environment's `bin` on `PATH` and variables such as
  `CONDA_PREFIX`). `proto` puts the overlay's `bin` and each tool's `bin` on
  `PATH` and sets `PROTO_HOME`. `mise` uses `mise env --json` (each installed
  tool's `bin` on `PATH` and the variables `mise env` reports).

### `userSpace`

What the Workspace user sets up in the home. A build runs it in this order:
`files`, then `tools`, then `setup` (with the tools' activation applied), then
the overlays.

| Field | Type | Meaning |
| --- | --- | --- |
| `files` | list of files | Files to write. |
| `setup` | list of steps | Shell steps to run, in order. |
| `toolManager` | `auto`, `mise`, or `proto`; optional | Tool manager for `tools`. `auto` (or omitted) uses `mise`. `proto` is rejected at this revision (use a `proto` overlay instead). A commit sets it from a changed tool manager file such as `mise.toml`. |
| `tools` | map of tool name to version | Tools installed with `mise` (from `/opt/rc/env-tools/mise` on Linux) before `setup` runs: into `~/.local/share/mise` in a Home environment, or into `<prefix>/.tools` (`/opt/rc/envs/<name>/.tools`) in a Prefix environment (both builds and edit sessions set `MISE_DATA_DIR` there). Activation is derived automatically with `mise env --json`. A commit proposes them from changed tool manager or version files. |
| `dotfiles` | object: `repository`, `ref`, `targetPath`, `installCommand`, `secretRef` | Rejected at this revision. Use a setup step that clones and installs your dotfiles. |
| `maintenance` | list of steps | Rejected at this revision. |

Each entry of `files`:

| Field | Type | Meaning |
| --- | --- | --- |
| `path` | string, required | A file under `~/` or `/workspace/`, without `..`. |
| `content` | string | The file's content. |
| `mode` | octal string, optional | The file mode, such as `"0600"`. Default `"0644"`. |
| `overwrite` | boolean, optional | Replace an existing file. Without it, an existing file is kept. |

`~/` is the home of the build: the home volume for a Home environment, and a
scratch directory, which is discarded, for a Prefix environment. A
`/workspace/` path is written into the build Pod's `/workspace`, which no
revision keeps. Files a commit proposes use `~/` or `/workspace/`,
`overwrite: true`, and the file's mode.

Each entry of `setup`:

| Field | Type | Meaning |
| --- | --- | --- |
| `run` | string, required | A shell script, run as the Workspace user. |
| `name` | string, optional | The step name in build status and logs. Default `setup-<index>`. |
| `workdir` | string, optional | The working directory: `~`, `~/...`, a relative path (under the home), `/workspace/...`, or another absolute path. Default: the home. |
| `timeout` | duration, optional | A positive Go duration, such as `10m`. The step fails when it runs longer. |
| `env` | map of [values](#values) | Variables for this step. |
| `os` | `linux`, `windows`, or `darwin`; optional | Run the step only on this OS. It is skipped elsewhere. |

A build stops at the first step that fails, and `rcctl env build --wait`
reports it. A commit never proposes setup steps, because it sees files, not
commands. Add steps with `rcctl env commit --edit`, as in
[Walkthrough 2](#walkthrough-2-capture-an-interactive-setup).

### `runtime`

What shells get when the environment is active. A revision made by a build or
by a commit adds these to its activation after the overlays' values and before
the environment's `spec.pathPrepend` and `spec.shellHooks`.

| Field | Type | Meaning |
| --- | --- | --- |
| `env` | map of [values](#values) | Variables to set, as written, without expansion. Only `literal` values are allowed. A `secret` value is rejected. |
| `pathPrepend` | list of strings | Directories to put in front of `PATH`, in order. They are used as written, without variable expansion. |
| `shellHook` | string | POSIX shell source that shells run on activation. It appears in the activation as the hook `envspec`. Processes started without a shell do not run it. |
| `workdir` | absolute path | Rejected: Workspace processes choose their own working directory. |

A build whose EnvSpec sets `runtime.workdir` or a secret `runtime.env` value
fails with reason `UnsupportedRuntime`. A commit with one is refused with
reason `InvalidPendingCommit`.

### Values

`system.env`, `system.layers[].env`, `userSpace.setup[].env`, and
`runtime.env` map variable names to values. A name must start with a letter
or `_` and contain only letters, digits, and `_`. Each value:

| Field | Type | Meaning |
| --- | --- | --- |
| `type` | `literal` or `secret`; required | |
| `value` | string, required | For `literal`, the value itself. For `secret`, the `id` of an entry in the environment's `spec.buildSecretRefs`. |
| `label` | string, optional | A display label. It is not used by builds. |

A `secret` value is read from the Secret that `spec.buildSecretRefs` names,
only while the step runs, and is never stored in a revision:

```yaml
spec:
  buildSecretRefs:
    - id: pip-token
      secretName: pip
      key: token
```

A step whose secret `id` is not in `spec.buildSecretRefs` fails with
`missing required build secret`.

## WorkspaceEnvironment fields used by environments

These fields are on the WorkspaceEnvironment, next to `image`, `storage`, and
the other existing fields:

| Field | Meaning |
| --- | --- |
| `image` | The runner image of the editor and build Pods, which new Workspaces copy. Optional: empty selects the controller's runner image for the environment's OS. `rcctl env create` requires `--image`. |
| `scope` | `Home` (default) or `Prefix`. Cannot be changed. |
| `envSpec.configMapRef` | The ConfigMap key holding the EnvSpec. A change of its content starts a build. `rcctl env build` and `rcctl env commit` keep it up to date. |
| `distribution.image` | Capture into `repository` on Linux; see [above](#distributionimage-and-capture). |
| `buildSecretRefs` | Secrets that steps can read; see [Values](#values). |
| `pathPrepend` | Extra `PATH` entries, after the derived activation. |
| `shellHooks` | Inline scripts (`name`, `script`) that shells source on activation, after the derived activation. |

A Workspace lists its environments in `spec.environments`, each with a
`name` and an optional `default: true` for one Prefix environment.
`rcctl workspace create --env NAME --default-env NAME` fills it in.
