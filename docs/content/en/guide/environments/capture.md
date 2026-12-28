# Interactive Setup {#capture-an-interactive-setup}

Instead of writing an <RcEnvSpec /> first, you can set an <RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment> up by hand in
a <RcEnvironmentDraft>draft</RcEnvironmentDraft>. When you <RcEnvironmentCommit>commit</RcEnvironmentCommit>, rc proposes an EnvSpec from the files you changed,
and you review it before it becomes the next <RcEnvironmentRevision>revision</RcEnvironmentRevision>.

Goal: set up a <RcHomeEnvironment /> by hand, with your dotfiles and a tool
downloaded into `~/.local/bin`, and keep it as a reviewable EnvSpec.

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

   `env edit` starts the editor <KubernetesPod /> if it is not running, and opens
   `/bin/bash` unless you name another shell, as in
   `rcctl env edit dev -- /bin/sh`. To run one command in the draft without a
   terminal, use `rcctl env exec dev -- COMMAND`. `rcctl env stop dev` stops
   an idle editor Pod and keeps the draft.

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
   a binary. It is in this <RcEnvironmentRevision>revision</RcEnvironmentRevision>'s volume, so <RcWorkspace>Workspaces</RcWorkspace> cloned from
   revision 2 have it, but a build from the <RcEnvSpec /> would not recreate it.
   [How a commit proposes an EnvSpec](#how-a-commit-proposes-an-envspec)
   explains the marks.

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

   > [!WARNING]
   > Inline files are stored in <KubernetesConfigMap>ConfigMaps</KubernetesConfigMap>, which are not secret. Do not
   > commit files that hold tokens. Remove them in the next step.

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

   After you confirm, the output ends with `Committed revision 2 of dev`.
   Without a terminal, `commit` needs `--yes`.

   The accepted EnvSpec is written back to the ConfigMap that `spec.envSpec`
   names, here `dev-envspec`, which the commit creates when `spec.envSpec`
   names none. A later build therefore never replays an older EnvSpec. A
   later edit session proposes changes on top of it, and
   `env build dev --file ...` would rebuild the environment from it on blank
   storage.

5. Create Workspaces from it:

   ```sh
   rcctl -n development workspace create mine --env dev
   ```

To change the environment later, run `env edit dev` again. The draft starts
from the current revision, and the next commit makes revision 3. `mine` stays
on revision 2.

## How a commit proposes an EnvSpec {#how-a-commit-proposes-an-envspec}

When the editor <KubernetesPod /> of `rcctl env edit` starts, <RcKube /> takes a snapshot of
the files it tracks: the home, and for a <RcPrefixEnvironment /> also its
directory. Shell histories, `~/.cache`, and rc's own `~/.rc` are never
tracked. `rcctl env commit` compares the <RcEnvironmentDraft>draft</RcEnvironmentDraft> with that snapshot and proposes
an <RcEnvSpec /> from the files that changed. The commands you typed are not
recorded, so it does not matter which shell or image you use.
`rcctl env exec` changes the draft in the same way. <TechWindows /> edit sessions are
not snapshotted yet.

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
     as only in the snapshot. In a <RcHomeEnvironment />, such a project is kept
     as plain files, with a warning, because only Prefix environments can
     hold overlays.
   - Tool manager files, such as `mise.toml` or `.tool-versions`, set
     `userSpace.toolManager` and `userSpace.tools`, and are kept as files.
     Builds install them with `mise` (into `~/.local/share/mise` in a Home
     environment or `<prefix>/.tools` in a Prefix environment) and derive
     their <RcActivation>activation</RcActivation> automatically (see [`userSpace`](../../reference/envspec.md#userspace)).
2. **Small text files are kept.** Any other changed text file up to 64 KiB
   under `~/` or `/workspace/` becomes a `userSpace.files` entry with its
   content and mode.
3. **The rest stays only in the snapshot.** Binary files, larger files,
   deleted files, and files elsewhere are listed as only in the snapshot or
   image. The <RcEnvironmentRevision>revision</RcEnvironmentRevision>'s volume still has them, so <RcWorkspace>Workspaces</RcWorkspace> cloned from it
   have them too. A build from the EnvSpec, on blank storage, does not.

Changes outside the tracked directories are not seen at all. This includes
packages installed into the root filesystem with `sudo apt-get install`. To
keep them, see [Add system packages](build.md#add-system-packages).

The review lists the declarations first, then every changed file with a mark:

| Mark | Meaning |
| --- | --- |
| `✓` | Kept: a manifest that declares something, a file kept as `userSpace.files`, or files a declared overlay installs, which a build installs again. |
| `✗` | Left out of the EnvSpec. The note says why, such as `(binary, only in the snapshot or image)`. |

Lines that start with `!` are warnings, such as a project that needs a Prefix
environment, or system changes without an image.

Limits:

- The tracked directories hold at most 250,000 paths. With more, a <RcEnvironmentCommit>commit</RcEnvironmentCommit>
  cannot tell what changed and fails.
- The review lists at most 1,000 changed files.
- Overlays install under `/opt/rc/envs`, so only a Prefix environment can keep
  them. `env commit` refuses them for a Home environment.
- Fields that nothing applies yet, such as `userSpace.dotfiles` or
  `platform.libc`, are rejected with reason `UnsupportedEnvSpecFields`.

## Next steps {#next-steps}

- [Add system packages](build.md#add-system-packages): keep packages that a commit cannot see.
- [Attach environments to a Workspace](use.md#attach-environments-to-a-workspace): use the committed revision.
- [EnvSpec reference](../../reference/envspec.md): the fields a commit proposes.
- [`rcctl env commit`](../../reference/cli/rcctl.md#rcctl-env-commit) and [`rcctl env edit`](../../reference/cli/rcctl.md#rcctl-env-edit): every flag.
