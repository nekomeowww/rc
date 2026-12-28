# Interactive Setup {#capture-an-interactive-setup}

You do not always know every package, dotfile, and tweak up front. Sometimes the
fastest way to set up an <RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment>
is to open a shell in a <RcEnvironmentDraft>draft</RcEnvironmentDraft> and
configure it by hand, just like a fresh dev machine. When you run <RcEnvironmentCommit>commit</RcEnvironmentCommit>,
`rc` diffs what changed, proposes a clean <RcEnvSpec /> for you to review, and
promotes the draft to the next <RcEnvironmentRevision>revision</RcEnvironmentRevision>.

Below, we configure a <RcHomeEnvironment /> interactively—adding dotfiles and a
binary downloaded into `~/.local/bin`—and turn that session into a reviewable
EnvSpec.

## Prerequisites {#prerequisites}

<Prerequisites check="kubectl get crd workspaceenvironments.workspaces.rc.ayaka.io
rcctl -n <namespace> env list
kubectl get storageclass
kubectl -n <namespace> auth can-i create workspaceenvironments.workspaces.rc.ayaka.io">
<Prerequisite title="rc is installed" command="kubectl get crd workspaceenvironments.workspaces.rc.ayaka.io">

The <RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment> <KubernetesCRD /> comes with rc. See [Installation](../deploy/installation.md).

</Prerequisite>
<Prerequisite title="rcctl reaches the namespace" command="rcctl -n <namespace> env list">

`rcctl` is installed and your kubeconfig points at the cluster. See [Command Line Interface](../cli/README.md#install).

</Prerequisite>
<Prerequisite title="A StorageClass that can clone volumes" command="kubectl get storageclass">

A <KubernetesCSI>CSI driver</KubernetesCSI> must provision it. Pass it with `--storage-class`, or make it the default. Kind's `standard` class cannot clone. See [StorageClass requirements](../operate/storage-volumes.md#storageclass-requirements).

</Prerequisite>
<Prerequisite title="You may create Environments" command="kubectl -n <namespace> auth can-i create workspaceenvironments.workspaces.rc.ayaka.io">

The command prints `yes`.

</Prerequisite>
</Prerequisites>

## Steps {#steps}

1. Create a <RcHomeEnvironment /> and open a shell in its <RcEnvironmentDraft>draft</RcEnvironmentDraft>:

   ```sh
   rcctl -n development env create dev \
     --image ghcr.io/nekomeowww/rc/runner:<version> \
     --storage-class csi-hostpath-sc

   rcctl -n development env edit dev
   ```

   - `env edit` starts the editor <KubernetesPod /> if needed and opens
     `/bin/bash` (pass another shell after `--`, such as
     `rcctl env edit dev -- /bin/sh`).
   - Run a one-off command without a terminal via
     `rcctl env exec dev -- COMMAND`, or stop an idle editor Pod while keeping
     the draft with `rcctl env stop dev`.

2. Configure the machine as you normally would, then exit the shell:

   ```sh
   curl -fsSL -o ~/.bashrc https://example.com/dotfiles/bashrc
   vim ~/.gitconfig
   mkdir -p ~/.local/bin && curl -fsSL -o ~/.local/bin/tool https://example.com/tool/releases/v1.2.3/tool-linux-amd64 && chmod +x ~/.local/bin/tool
   exit
   ```

3. Preview the proposal without committing:

   ```sh
   rcctl -n development env commit dev --dry-run
   ```

   The summary classifies every changed file:

   ```text
     Changed files:
     ✓ ~/.bashrc   → kept as file
     ✓ ~/.gitconfig   → kept as file
     ✗ ~/.local/bin/tool                       (binary, only in the snapshot or image)
   ```

   Your dotfiles are plain text, so they are captured under `userSpace.files`.
   The downloaded binary stays in this <RcEnvironmentRevision>revision</RcEnvironmentRevision>'s
   volume—so <RcWorkspace>Workspaces</RcWorkspace> cloned from revision 2 have
   it—but a future build from the <RcEnvSpec /> on blank storage would not
   recreate it (see [How a commit proposes an EnvSpec](#how-a-commit-proposes-an-envspec)).

   Below the summary, `--dry-run` prints the proposed EnvSpec:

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

   > [!WARNING]
   > Inline files are stored in <KubernetesConfigMap>ConfigMaps</KubernetesConfigMap>, which are not secret. Do not
   > commit files that hold tokens. Remove them in the next step.

4. Commit the draft, using `--edit` to open the proposed EnvSpec in `$EDITOR`
   first so you can add a `setup` step that downloads the binary on future
   builds too:

   ```sh
   rcctl -n development env commit dev --edit
   ```

   ```yaml
   userSpace:
       setup:
           - name: tool
             run: mkdir -p ~/.local/bin && curl -fsSL -o ~/.local/bin/tool https://example.com/tool/releases/v1.2.3/tool-linux-amd64 && chmod +x ~/.local/bin/tool
   ```

   - Confirming finishes with `Committed revision 2 of dev` (in non-interactive
     scripts, pass `--yes`).
   - The accepted EnvSpec is saved back to the ConfigMap referenced by
     `spec.envSpec` (here `dev-envspec`, created automatically if unset). Future
     edit sessions build on top of it, and `env build dev --file ...` replays
     from it on blank storage without ever drifting back to an older spec.

5. Create Workspaces from the committed revision:

   ```sh
   rcctl -n development workspace create mine --env dev
   ```

To iterate later, run `env edit dev` again: the draft starts from the current
revision, and the next commit produces revision 3 while `mine` stays pinned on
revision 2.

## How a commit proposes an EnvSpec {#how-a-commit-proposes-an-envspec}

When the editor <KubernetesPod /> starts, <RcKube /> snapshots the tracked
directories: home, plus the prefix directory for a <RcPrefixEnvironment />
(shell histories, `~/.cache`, and `rc`'s own `~/.rc` are always excluded). On
`rcctl env commit`, `rc` diffs the <RcEnvironmentDraft>draft</RcEnvironmentDraft>
against that snapshot to propose an <RcEnvSpec />. Because it inspects file
changes rather than shell history, any shell or image works identically, and
`rcctl env exec` changes are tracked the same way. On <TechWindows />, edit
sessions are not snapshotted yet.

The proposal is assembled in three passes:

1. **Changed manifests become declarations.** Every directory with a changed
   file runs through the same toolchain detection `rc` uses for repositories:
   - Inside a Prefix environment, changed `pixi.toml` (with `pixi.lock`) and
     `.prototools` manifests become `pixi` or `proto` overlays. Files installed
     into adjacent hidden directories such as `.pixi/` are marked as rebuilt
     because a build restores them from the manifest, while other generated
     files such as proto's `tools/` are marked as snapshot-only. Inside a <RcHomeEnvironment />,
     those projects are kept as plain files with a warning because only Prefix
     environments can hold overlays.
   - Tool manager configs such as `mise.toml` or `.tool-versions` populate
     `userSpace.toolManager` and `userSpace.tools` while staying as files.
     Builds install them with `mise` (into `~/.local/share/mise` for Home or
     `<prefix>/.tools` for Prefix) and derive their <RcActivation>activation</RcActivation>
     automatically (see [`userSpace`](../../reference/envspec.md#userspace)).
2. **Small text files become inline files.** Other modified text files up to
   64 KiB under `~/` or `/workspace/` become `userSpace.files` entries with
   their contents and file mode.
3. **Everything else remains snapshot-only.** Binaries, larger files, deletions,
   and files outside tracked paths are marked as only in the snapshot or image.
   They stay in the <RcEnvironmentRevision>revision</RcEnvironmentRevision>'s
   volume for cloned <RcWorkspace>Workspaces</RcWorkspace>, but a clean build
   from the EnvSpec will not recreate them.

Changes outside tracked directories—such as OS packages installed with
`sudo apt-get install`—are not seen at all; see
[Add system packages](build.md#add-system-packages) to keep those.

The review lists declarations first, followed by each changed file and its mark:

| Mark | Meaning |
| --- | --- |
| `✓` | Kept: a manifest that declares something, a file kept as `userSpace.files`, or files a declared overlay installs, which a build installs again. |
| `✗` | Left out of the EnvSpec. The note says why, such as `(binary, only in the snapshot or image)`. |

Lines starting with `!` are warnings—for example, a project that requires a
Prefix environment, or system changes without an image target.

Keep these limits in mind:

- Tracked directories may contain at most 250,000 paths; above that, a <RcEnvironmentCommit>commit</RcEnvironmentCommit>
  cannot diff changes and fails.
- The review summary lists at most 1,000 changed files.
- Because overlays install under `/opt/rc/envs`, `env commit` rejects overlays
  in a Home environment.
- Fields with no runtime handler yet, such as `userSpace.dotfiles` or
  `platform.libc`, are rejected with `UnsupportedEnvSpecFields`.

## Next steps {#next-steps}

- [Add system packages](build.md#add-system-packages): keep packages that a commit cannot see.
- [Attach environments to a Workspace](use.md#attach-environments-to-a-workspace): use the committed revision.
- [EnvSpec reference](../../reference/envspec.md): the fields a commit proposes.
- [`rcctl env commit`](../../reference/cli/rcctl.md#rcctl-env-commit) and [`rcctl env edit`](../../reference/cli/rcctl.md#rcctl-env-edit): every flag.
