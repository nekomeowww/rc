# Environments

Setting up compilers, language runtimes, and dotfiles by hand every time you
spin up a new <RcWorkspace /> quickly gets tedious—and drifts across machines.
An <RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment> (the
`WorkspaceEnvironment` resource) turns that setup into a repeatable, versioned
starting point that you can review, rebuild, and track in <TechGit />.

Define your toolchain once in an <RcEnvSpec /> (or capture it from an
interactive session), and every new Workspace clones the ready-made result in
seconds instead of re-running installation scripts from scratch. Ready to jump
straight into a guide? Skip to [In this section](#in-this-section).

## Prerequisites {#prerequisites}

- <Rcctl /> installed and configured against a cluster running `rc`. See the
  [Quick start](../get-started/quick-start.md).
- A <KubernetesStorageClass /> that supports <KubernetesCSIVolumeClone>CSI volume cloning</KubernetesCSIVolumeClone>.
  See [Storage volumes](../operate/storage-volumes.md#storageclass-requirements).

Examples across this section use the <KubernetesNamespace>namespace</KubernetesNamespace>
`development`, the StorageClass `csi-hostpath-sc`, and the <RcRunnerImage>runner image</RcRunnerImage>
`ghcr.io/nekomeowww/rc/runner:<version>`—replace them with your own, matching
the runner image to your controller's release (see
[Choose a runner image](../cli/workspace.md#choose-a-runner-image)). `rcctl env`
also accepts the aliases `rcctl environment` and `rcctl environments`.

## What an Environment is {#what-an-environment-is}

```mermaid
flowchart LR
  spec["EnvSpec file"] -- "rcctl env build" --> rev["Revision N<br/>volume (+ image)<br/>activation"]
  draft["Draft<br/>rcctl env edit"] -- "rcctl env commit" --> rev
  rev -- "CSI clone when a<br/>Workspace pins it" --> ws["Workspace"]
  ws -- "shell starts" --> act["enva activation<br/>PATH and variables"]
```

### The EnvSpec is the environment {#the-envspec-is-the-environment}

Think of an <RcEnvSpec /> the way you think of a Dockerfile for a container
image: it is the declarative source of truth for everything an Environment
installs and configures, in order:

- system packages and root-level setup;
- toolchain declarations, such as a pixi project, a proto tool list, or mise
  tools;
- files written into the home directory;
- shell steps run as the <RcWorkspace /> user;
- environment variables and `PATH` entries active when a shell starts.

Here is a compact example:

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

Walk through building this file section by section in
[Write an EnvSpec](envspec.md), or look up every field in the
[EnvSpec reference](../../reference/envspec.md).

Everything else is a cache of that script. Each <RcEnvironmentRevision>environment revision</RcEnvironmentRevision>
stores a prepared volume (a <KubernetesPVC />) and, optionally, an OCI image. Workspaces
clone those volumes because cloning takes seconds instead of minutes, while the
EnvSpec remains the source of truth you can read, review, edit, and rebuild at
any time.

You can produce a new revision in two ways:

| Way | What you do | What rc does |
| --- | --- | --- |
| Build | Write an EnvSpec file and run `rcctl env build` | Runs the EnvSpec in a build <KubernetesPod /> on blank storage |
| Edit and commit | Open a shell in a <RcEnvironmentDraft>draft</RcEnvironmentDraft> with `rcctl env edit`, configure things by hand, and run `rcctl env commit` | Proposes an EnvSpec from the files you changed for review, then saves the draft as the next revision |

### Home and Prefix environments {#home-and-prefix-environments}

Every Environment chooses a scope (`spec.scope`) at creation time, and that
scope cannot change later:

| | Home | Prefix |
| --- | --- | --- |
| Provides | the Workspace's <RcRunnerImage>runner image</RcRunnerImage> and home volume | one directory, `/opt/rc/envs/<name>` |
| Per Workspace | at most one | any number |
| Active | always | when it is the default, or inside `enva shell <name>` / `enva run <name>` |
| Writable in the Workspace | yes, the home is the Workspace's own copy | no, it is mounted read-only |
| Edit sessions write to | the home | `/opt/rc/envs/<name>`. The home is a scratch directory that is thrown away. |
| Can hold overlays | no | yes |
| Can change the system | yes, with an image (see [Add system packages](build.md#add-system-packages)) | no |

Keep two rules in mind when combining them:

- **Install Prefix tools under `$RC_ENV_PREFIX`.** The variable holds the <RcPrefixEnvironment />'s
  directory (`/opt/rc/envs/<name>`) during edit sessions, builds, replays, and
  active shells. Anything written to home is discarded; an empty prefix fails
  builds with `EmptyPrefix` and is refused by `rcctl env commit`.
- **Mix one Home with many Prefixes.** Put your dotfiles and shell preferences
  in a <RcHomeEnvironment />, and package each language or project toolchain in
  its own Prefix environment. A Workspace using only Prefix environments supplies
  its own `--image` and `--storage-class`.

### Activation and `enva` {#activation-and-enva}

What a shell inherits from an Environment—directories prepended to `PATH`,
environment variables, and shell hooks—is its <RcActivation>activation</RcActivation>,
computed once when a revision is created.

Inside a Workspace, the Home environment and the default Prefix environment are
always active. To inspect other mounted Prefix environments or switch toolchains
per shell (`enva shell node`, `enva run node -- npm test`), use <RcEnva />, a
small binary installed next to <RcKube /> on `PATH`. See
[Activate environments in a shell](use.md#activate-environments-in-a-shell).

### Revisions and pinning {#revisions-and-pinning}

Every <RcEnvironmentBuild>build</RcEnvironmentBuild> or <RcEnvironmentCommit>commit</RcEnvironmentCommit>
creates an immutable revision with a monotonically increasing number assigned by
the controller. Each revision records:

- its EnvSpec, stored in a <KubernetesConfigMap /> named `<env>-rev-<n>`;
- its <RcActivation>activation</RcActivation> (`PATH` entries, environment
  variables, and shell hooks);
- its volume—and, when image capture is enabled, its OCI image.

A Workspace pins the current revision of each attached Environment the first
time it uses it, so later updates never break running Workspaces. Unpinned
revisions are automatically cleaned up except for the newest three. See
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
