# Environments

An <RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment> (the WorkspaceEnvironment resource) is a reusable setup
for <RcWorkspace>Workspaces</RcWorkspace>: the tools, dotfiles, and language runtimes that every new
Workspace starts with. Use one when several Workspaces need the same
toolchain, or when you want a setup you can review, rebuild, and keep in <TechGit />
instead of installing tools by hand in each Workspace.

This page explains what an Environment is. The pages of this section show how
to create one, capture one from an interactive session, attach it to
Workspaces, and keep it up to date; [In this section](#in-this-section) links
to each of them.

## Prerequisites {#prerequisites}

- `rcctl` and a cluster with rc installed. See the [Quick start](../get-started/quick-start.md).
- A <KubernetesStorageClass /> that supports <KubernetesCSIVolumeClone>CSI volume cloning</KubernetesCSIVolumeClone>. See
  [Storage volumes](../operate/storage-volumes.md#storageclass-requirements).

The examples use the <KubernetesNamespace>namespace</KubernetesNamespace> `development`, the StorageClass
`csi-hostpath-sc`, and the <RcRunnerImage>runner image</RcRunnerImage> `ghcr.io/nekomeowww/rc/runner:<version>`.
Replace them with your own. Use the runner image of the rc release that your
controller runs (see [Choose a runner image](../cli/workspace.md#choose-a-runner-image)).
`rcctl env` also answers to `rcctl environment` and `rcctl environments`.

## What an Environment is {#what-an-environment-is}

```mermaid
flowchart LR
  spec["EnvSpec file"] -- "rcctl env build" --> rev["Revision N<br/>volume (+ image)<br/>activation"]
  draft["Draft<br/>rcctl env edit"] -- "rcctl env commit" --> rev
  rev -- "CSI clone when a<br/>Workspace pins it" --> ws["Workspace"]
  ws -- "shell starts" --> act["enva activation<br/>PATH and variables"]
```

### The EnvSpec is the environment {#the-envspec-is-the-environment}

An environment is described by a script, the <RcEnvSpec />, much as a Dockerfile
describes an image. An EnvSpec lists what to install and in which order:

- system packages and root-level steps;
- toolchain declarations, such as a pixi project, a proto tool list, or mise
  tools;
- files to write into the home;
- shell steps to run as the <RcWorkspace /> user;
- variables and `PATH` entries that shells get when the environment is
  active.

A small EnvSpec, with what each part does:

```yaml
schemaVersion: envspec/v1                       # always envspec/v1
platform:
  arch: amd64                                   # amd64 or arm64
base:
  image: ghcr.io/nekomeowww/rc/runner:<version> # the image it starts from
userSpace:
  tools:                                        # installed with mise, on PATH in every shell
    node: "22"
  files:                                        # written into the home
    - path: ~/.gitconfig
      content: |
        [init]
          defaultBranch = main
  setup:                                        # shell steps, run in order as the Workspace user
    - name: pnpm
      run: npm install --global pnpm@9
runtime:                                        # what shells get when the environment is active
  env:
    EDITOR:
      type: literal
      value: vim
```

[Write an EnvSpec](envspec.md) builds this file step by step and explains
each section. The [EnvSpec reference](../../reference/envspec.md) lists every field.

Everything else is a cache of that script. Each <RcEnvironmentRevision>environment revision</RcEnvironmentRevision> keeps a
copy of a volume (a <KubernetesPVC />) and, optionally, an OCI image. Workspaces use those
caches because cloning a volume is faster than running the script again, but
the EnvSpec is what counts. You can read it, review it, change it, and build
it again.

There are two ways to make a new revision:

| Way | What you do | What rc does |
| --- | --- | --- |
| Build | Write an EnvSpec file and run `rcctl env build` | Runs the EnvSpec in a build <KubernetesPod /> on blank storage |
| Edit and commit | Open a shell in a <RcEnvironmentDraft>draft</RcEnvironmentDraft> with `rcctl env edit`, set things up by hand, and run `rcctl env commit` | Turns the files you changed into an EnvSpec, shows it to you for review, and saves the draft as the next revision |

### Home and Prefix environments {#home-and-prefix-environments}

An environment's scope (`spec.scope`) is set when you create it and cannot be
changed.

| | Home | Prefix |
| --- | --- | --- |
| Provides | the Workspace's <RcRunnerImage>runner image</RcRunnerImage> and home volume | one directory, `/opt/rc/envs/<name>` |
| Per Workspace | at most one | any number |
| Active | always | when it is the default, or inside `enva shell <name>` / `enva run <name>` |
| Writable in the Workspace | yes, the home is the Workspace's own copy | no, it is mounted read-only |
| Edit sessions write to | the home | `/opt/rc/envs/<name>`. The home is a scratch directory that is thrown away. |
| Can hold overlays | no | yes |
| Can change the system | yes, with an image (see [Add system packages](build.md#add-system-packages)) | no |

`RC_ENV_PREFIX` holds the directory of a <RcPrefixEnvironment />
(`/opt/rc/envs/<name>`). It is set in its edit sessions, in its builds and
replays, and in shells where it is active. In a Prefix environment, install
into that directory. Anything written to the home is lost. A Prefix build that
leaves the directory empty fails with reason `EmptyPrefix`, and
`rcctl env commit` refuses to commit an empty one.

A Workspace can mix them: one <RcHomeEnvironment /> for your dotfiles and shell
setup, and one Prefix environment per toolchain. A Workspace with only Prefix
environments uses its own `--image` and `--storage-class`.

### Activation and `enva` {#activation-and-enva}

Activation is what a shell gets from an Environment: directories in front of
`PATH`, environment variables, and shell hooks. rc computes it when it makes a
revision. In a Workspace, the Home environment and the default Prefix
environment are always active. `enva`, a small tool next to `rc-kube` on
`PATH`, lists the mounted Prefix environments and switches between them per
shell (`enva shell node`, `enva run node -- npm test`). See
[Activate environments in a shell](use.md#activate-environments-in-a-shell).

### Revisions and pinning {#revisions-and-pinning}

Every build or commit makes a new revision with a number that only goes up.
The controller assigns these numbers. Each revision stores:

- its EnvSpec, in a <KubernetesConfigMap /> named `<env>-rev-<n>`;
- its <RcActivation>activation</RcActivation>: the variables, `PATH` entries, and shell hooks that a shell
  gets when the environment is active;
- its volume and, when the environment captures images, its image.

A Workspace pins the current revision of each of its environments when it
first uses them. Later revisions do not change existing Workspaces. Revisions
that no Workspace pins are deleted, except for the newest three. See
[Move a Workspace to a newer revision](use.md#move-a-workspace-to-a-newer-revision).

## In this section {#in-this-section}

<Cards min="15rem">

<Card icon="i-lucide-file-code" title="Write an EnvSpec" link="envspec.md">
A step-by-step tutorial: tools, files, setup steps, and what shells get.
</Card>
<Card icon="i-lucide-hammer" title="Create & Build" link="build.md">

Create an Environment, build it from an EnvSpec file, and add system packages.

</Card>

<Card icon="i-lucide-camera" title="Interactive" link="capture.md">

Set things up by hand in a draft, then commit the result as a reviewable EnvSpec.

</Card>

<Card icon="i-lucide-plug" title="Attach & Activate" link="use.md">

Attach Environments to Workspaces, switch them with `enva`, update, inspect, and delete them.

</Card>

<Card icon="i-lucide-flask-round" title="Examples" link="examples/README.md">

Complete walkthroughs: Node.js and Python, Go, dotfiles, Dev Containers, and PyTorch.

</Card>

<Card icon="i-lucide-book-marked" title="EnvSpec Reference" link="../../reference/envspec.md">

Every EnvSpec field, and the WorkspaceEnvironment fields that builds use.

</Card>

</Cards>

## Next steps {#next-steps}

- [`rcctl env`](../cli/env.md): the Environment commands of the command line.
- [Concepts](../get-started/concepts.md): how Environments relate to Workspaces.
- [Storage volumes](../operate/storage-volumes.md): the volume modes Environment volumes use.
- [EnvSpec design notes](../../../../ai/references/envspec/INDEX.md): why the EnvSpec looks the way it does.
