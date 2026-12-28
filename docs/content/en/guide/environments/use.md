# Attach and Activate Environments

Once your <RcWorkspaceEnvironment>Environments</RcWorkspaceEnvironment> are
ready, you can compose them freely on any <RcWorkspace />—pairing one personal <RcHomeEnvironment />
with as many shared <RcPrefixEnvironment>Prefix environments</RcPrefixEnvironment>
as your project needs, and switching toolchains per shell with <RcEnva />
without restarting your Workspace.

Below, we attach Environments to Workspaces, roll out updates as new <RcEnvironmentRevision>revisions</RcEnvironmentRevision>,
control shell <RcActivation>activation</RcActivation>, move Workspaces to newer
revisions, and inspect or delete Environments.

## Prerequisites {#prerequisites}

<Prerequisites check="rcctl -n <namespace> env list
kubectl -n <namespace> get workspaceenvironments
kubectl -n <namespace> auth can-i create workspaces.workspaces.rc.ayaka.io">
<Prerequisite title="rcctl reaches the namespace" command="rcctl -n <namespace> env list">

`rcctl` is installed and your kubeconfig points at the cluster. See [Command Line Interface](../cli/README.md#install).

</Prerequisite>
<Prerequisite title="The Environments are Ready" command="kubectl -n <namespace> get workspaceenvironments">

The `Ready` column is `True`. See [Create and Build Environments](../environments/build.md) or [Interactive Setup](../environments/capture.md).

</Prerequisite>
<Prerequisite title="You may create Workspaces" command="kubectl -n <namespace> auth can-i create workspaces.workspaces.rc.ayaka.io">

The command prints `yes`.

</Prerequisite>
</Prerequisites>

## Attach environments to a Workspace {#attach-environments-to-a-workspace}

A <RcWorkspace /> mounts at most one <RcHomeEnvironment /> and any number of <RcPrefixEnvironment>Prefix environments</RcPrefixEnvironment>.
Pass each with `--env`, and pick which Prefix environment new shells activate by
default with `--default-env`:

```sh
rcctl -n development workspace create dev --env ubuntu-dev --env py --env node --default-env py
```

In a Workspace manifest, the same attachment lives under `spec.environments`:

```yaml
spec:
  environments:
    - name: ubuntu-dev     # Home: provides the image and the home volume
    - name: py             # Prefix
      default: true
    - name: node           # Prefix
```

Every attached <RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment> must
be `Ready`. Here is what the Workspace receives:

- **From a Home environment:** its <RcRunnerImage>runner image</RcRunnerImage>
  (or captured image) and a <KubernetesCSIVolumeClone>clone</KubernetesCSIVolumeClone>
  of its home volume. When `--storage-class` and `--size` are omitted, the
  Workspace inherits the Environment's storage settings (a larger `--size` is
  allowed).
- **From each Prefix environment:** its own clone of the Environment's volume,
  mounted read-only at `/opt/rc/envs/<name>`.

Two extra workflows to know:

- **Temporary runs:** pass `rcctl run --environment NAME` to launch a <RcTemporaryWorkspace>temporary Workspace</RcTemporaryWorkspace>
  with that Environment, or save a default for the current kubeconfig context
  and namespace with `rcctl env default NAME`.
- **Existing Workspaces:** append an Environment to `spec.environments`. It pins
  that Environment's current <RcEnvironmentRevision>revision</RcEnvironmentRevision>
  and takes effect the next time the <RcWorkspacePod /> starts.

## Update an environment {#update-an-environment}

Updates always produce a new <RcEnvironmentRevision>revision</RcEnvironmentRevision>.
Running <RcWorkspace>Workspaces</RcWorkspace> stay on the revision they pinned,
while new Workspaces pick up the latest one:

| You changed | Do this | Result |
| --- | --- | --- |
| The <RcEnvSpec /> file | `rcctl env build NAME --file FILE --wait` | A new revision, built on blank storage. An EnvSpec that the current revision already has is not built again. |
| Nothing, but the last build failed for a transient reason | `rcctl env build NAME --retry --wait` | The last failed EnvSpec is built again. |
| Something by hand | `rcctl env edit NAME`, then `rcctl env commit NAME` | The <RcEnvironmentDraft>draft</RcEnvironmentDraft> starts from the current revision. The <RcEnvironmentCommit>commit</RcEnvironmentCommit> makes the next revision. |
| Only `spec.pathPrepend` or `spec.shellHooks` | `kubectl patch workspaceenvironment NAME ...` | A new revision with the same volume and new <RcActivation>activation</RcActivation>. Nothing runs again. |
| The <KubernetesConfigMap /> that `spec.envSpec` names | Edit it (for example with GitOps) | A change of its content starts a build. |

To upgrade an existing Workspace to the newer revision, see
[Move a Workspace to a newer revision](#move-a-workspace-to-a-newer-revision).

## Activate environments in a shell {#activate-environments-in-a-shell}

Activation defines the `PATH` entries, environment variables, and shell hooks a
shell receives from an Environment. `rc` computes it when creating each revision
in three layers:

1. `userSpace.tools` (`mise`) and overlays (`pixi`, `proto`, `mise`) contribute
   their own variables and `PATH` entries (for example from `pixi shell-hook` or
   `mise env --json`);
2. the <RcEnvSpec />'s `runtime` section adds variables, `PATH` entries, and a
   shell hook;
3. the Environment's `spec.pathPrepend` and `spec.shellHooks` layer on last.

Plain `userSpace.setup` steps do not contribute to activation—their effects live
in your dotfiles, which shells read directly.

Inside a <RcWorkspace />, the <RcHomeEnvironment /> is always active, and new
shells also activate the default <RcPrefixEnvironment />. Processes launched
without a shell—such as `rcctl exec dev -- python3 script.py`—inherit the Home
environment and default Prefix environment as well.

### Switch with `enva` {#switch-with-enva}

Use <RcEnva /> to inspect mounted Prefix environments, open a subshell with
another toolchain active, or run a single command inside one:

```sh
enva list                          # every Prefix environment; * marks active ones (--json for scripts)
enva status                        # active, default, and mounted environments (--json for scripts)
enva shell node                    # start a subshell with node active (exit or Ctrl-D to leave)
enva shell py,node                 # stack multiple environments (later names layer on top)
enva run node -- npm --version     # run a single command in node without changing the current shell
enva env node                      # print POSIX export/unset statements (use with eval "$(enva env node)")
enva env node --shell fish         # fish syntax (also supports --shell pwsh and --json)
```

Because `enva` sits next to <RcKube /> on `PATH`, it works in `bash`, `zsh`,
`sh`, `fish`, PowerShell, and non-interactive `rcctl exec` commands with no
shell function injection required. You can also invoke it as `rc-kube enva`.

### Shell startup files {#shell-startup-files}

When a shell starts, `/run/rc/env/profile.sh` (`C:\run\rc\env\profile.ps1` on <TechWindows />)
restores `PATH` after login shells reset it and sources the shell hooks for the
Home environment and active Prefix environments:

| Shell | How it reads the profile |
| --- | --- |
| `sh` | Through `ENV`, which <RcKube /> sets |
| `bash` | When the image's startup files source it. The rc <RcRunnerImage>runner image</RcRunnerImage> does this from `/etc/profile.d/zz-rc-env.sh` and `/etc/bash.bashrc`. With another image, add `. /run/rc/env/profile.sh` to its startup files or to your `~/.bashrc`. |
| `zsh` | Add `. /run/rc/env/profile.sh` to `~/.zshrc` |
| PowerShell (Windows) | Dot-source `C:\run\rc\env\profile.ps1` |

Edit sessions do not depend on these startup files: the editor's `rc-kube`
snapshots files regardless of which shell you run.

### What is and is not isolated {#what-is-and-is-not-isolated}

Environments are not containers inside the <RcWorkspace />—they only change what
your shell resolves first:

- **Runner image tools remain behind activated paths.** Activation prepends
  directories to `PATH` and sets variables. Because the official <RcRunnerImage>runner image</RcRunnerImage>
  ships <TechNodejs /> and <TechPython /> 3, exiting an `enva shell` (or using
  no overriding <RcPrefixEnvironment />) falls back to the image's versions.
- **All Prefix environments stay mounted.** Only activation switches; any
  program can still invoke tools from another mounted Prefix by full path.
- **Processes share workspace state.** Every process in the Workspace shares
  home, `/workspace`, and the network.
- **Prefix environments never alter the OS.** A Prefix environment's `system`
  section never reaches a Workspace.

## Move a Workspace to a newer revision {#move-a-workspace-to-a-newer-revision}

A <RcWorkspace /> stays on the <RcEnvironmentRevision>revisions</RcEnvironmentRevision>
it pinned—in-place upgrades are not supported yet. To move to a newer revision,
create a new Workspace and keep two behaviors in mind:

- A <RcHomeEnvironment /> is cloned into the Workspace's home, so the new
  Workspace starts fresh from the newer revision's home without carrying over
  changes from the old Workspace's home.
- Removing a <RcPrefixEnvironment /> from a Workspace and adding it back reuses
  the volume that Workspace already created for it rather than cloning the newer
  revision.

Run `rcctl workspace get` to see pinned versions under `Pinned environments`
(for example `dev@2 (Clone), py@3 (Clone)`). When a Home environment advances to
a newer revision, the Workspace reports `Outdated: True` with reason
`EnvironmentAdvanced`.

## Inspect environments {#inspect-environments}

Inspect Environments with `rcctl`:

```sh
rcctl -n development env list
rcctl -n development env get py
rcctl -n development env show py              # the EnvSpec of the current revision
rcctl -n development env show py --revision 2
```

- `env list` summarizes scope, current <RcEnvironmentRevision>revision</RcEnvironmentRevision>,
  readiness, and latest build (an EnvSpec-backed environment shows
  `False (AwaitingBuild)` until its first build replaces the blank revision).
- `env get` expands the image, all revisions (with EnvSpec digests, volumes, and
  images), the current <RcActivation>activation</RcActivation>, the latest build
  status (including any failed step and error message), conditions, and how many <RcWorkspace>Workspaces</RcWorkspace>
  still pin older revisions.
- `env show` prints the stored EnvSpec for a revision.

The same fields are available directly through <KubernetesKubectl />:

```sh
kubectl -n development get workspaceenvironment py -o yaml     # status.revisions, status.activation, status.build, conditions
kubectl -n development get configmap py-rev-2 -o jsonpath='{.data.envspec\.yaml}'   # the EnvSpec of revision 2
```

### Conditions {#conditions}

Check a <RcWorkspaceEnvironment />'s conditions to diagnose failures:

| Condition | Meaning |
| --- | --- |
| `Ready` | The current revision can be used by Workspaces. An environment with `spec.envSpec` is not `Ready` until its first build succeeds (reason `AwaitingBuild`, or the reason the build failed). After that, a failed rebuild leaves `Ready` `True`: the last good revision stays usable. |
| `Built` | The latest build of `spec.envSpec`, including a failed rebuild that `Ready` does not show. When it is `False`, the reason is one of `Building`, `BuildFailed`, `InvalidEnvSpec`, `EnvSpecNotFound`, `UnsupportedEnvSpecFields`, `UnsupportedRuntime`, `OverlaysNeedPrefix`, `OverlayOutsidePrefix`, or `EmptyPrefix`. |
| `RuntimeResolved`, `RevisionReady`, `StorageReady` | The parts of `Ready`. `Ready` copies the reason of the first of them that is `False`. |
| `Committed` | The latest `rcctl env commit`. A rejected commit reports `NoDraft`, `ActiveProcesses`, `DraftMissing`, `InvalidPendingCommit`, `UnsupportedEnvSpecFields`, `UnsupportedRuntime`, `OverlaysNeedPrefix`, or `EnvSpecConflict`. A commit that captures the system part reports `CapturingSystem`, or `CaptureFailed` (commit again to retry). |
| `DraftReady` | The <RcEnvironmentDraft>draft</RcEnvironmentDraft> volume and the editor <KubernetesPod /> of `rcctl env edit`. |
| `SystemChangesNeedImage` | The current revision of a <TechLinux /> <RcHomeEnvironment /> changes the system without an image, so Workspaces refuse it. See [Add system packages](build.md#add-system-packages). |

## Delete an environment {#delete-an-environment}

```sh
rcctl -n development env delete py
```

Deleting an <RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment> removes
its <RcEnvironmentRevision>revisions</RcEnvironmentRevision>, volumes, and <RcEnvironmentDraft>draft</RcEnvironmentDraft>.
It prompts for confirmation on a terminal; pass `--yes` in non-interactive
environments.

## Next steps {#next-steps}

- [Examples](examples/README.md): complete Environments attached to Workspaces.
- [`rcctl workspace`](../cli/workspace.md): the other Workspace flags.
- [`rcctl env`](../../reference/cli/rcctl.md#rcctl-env): every Environment command and flag.
