<script setup lang="ts">
import type { ConceptGroup, ConceptMapLabels } from '../../../../.vitepress/components/concepts/types'

import ConceptMap from '../../../../.vitepress/components/concepts/ConceptMap.vue'

const labels: ConceptMapLabels = {
  total: 'terms to learn, in {groups} groups',
  count: '{count} terms',
  onPage: 'On this page',
  reference: 'Reference',
  proposed: 'Proposed',
  close: 'Close',
  hint: 'Hover, focus, or tap a term to see how it works.',
}

const groups: ConceptGroup[] = [
  {
    id: 'code',
    title: 'Code',
    icon: 'i-lucide-git-fork',
    anchor: '#code-repositories-and-worktrees',
    terms: [
      {
        name: 'Repository',
        icon: 'i-lucide-database',
        summary: 'A named mirror of a Git remote, stored on a parent PVC. It tracks one Git ref. You do not work in it directly; you create Worktrees from it.',
        anchor: '#repository',
        reference: '../../reference/crds/repositories/repository.md',
        guides: [{ text: 'Mirror and sync', link: '../cli/repo.md' }],
      },
      {
        name: 'Repository sync',
        icon: 'i-lucide-refresh-cw',
        summary: 'A one-time request that makes the parent PVC match the remote and the tracked ref again. It replaces local changes in the parent and never touches existing Worktrees.',
        anchor: '#repository',
        reference: '../../reference/crds/repositories/repository-sync.md',
        guides: [{ text: 'Mirror and sync', link: '../cli/repo.md' }],
      },
      {
        name: 'Worktree',
        icon: 'i-lucide-git-branch',
        summary: 'An independent child PVC, cloned from the parent PVC with a CSI volume clone. It has its own complete Git repository. Ownership decides whether it is deleted with a Workspace.',
        anchor: '#worktree',
        reference: '../../reference/crds/repositories/worktree.md',
        guides: [{ text: 'Create a Worktree', link: '../cli/worktree.md' }],
      },
      {
        name: 'Workspace mount',
        icon: 'i-lucide-folder-input',
        summary: 'Connects a path under /workspace in a Workspace to a writable Worktree or a read-only Repository.',
        anchor: '#workspace-mount',
        guides: [{ text: 'Mount Worktrees', link: '../cli/workspace.md#mount-worktrees' }],
      },
    ],
  },
  {
    id: 'credentials',
    title: 'Credentials',
    icon: 'i-lucide-key-round',
    anchor: '#credentials',
    terms: [
      {
        name: 'Credential',
        icon: 'i-lucide-key',
        summary: 'A Git or process credential that refers to a Secret in the same namespace. A process gets it only when you select it, for example with --credential.',
        anchor: '#credentials',
        reference: '../../reference/crds/configs/credential.md',
        guides: [{ text: 'Credentials', link: '../operate/security/credentials.md' }],
      },
      {
        name: 'AgentCredential',
        icon: 'i-lucide-bot',
        summary: 'The credential file of one coding agent, such as a Codex auth.json. You select it with --agent-credential.',
        anchor: '#credentials',
        reference: '../../reference/crds/configs/agent-credential.md',
        guides: [{ text: 'Credentials', link: '../operate/security/credentials.md' }],
      },
    ],
  },
  {
    id: 'workspaces',
    title: 'Workspaces',
    icon: 'i-lucide-monitor',
    anchor: '#workspaces',
    terms: [
      {
        name: 'Workspace',
        icon: 'i-lucide-laptop',
        summary: 'A named, persistent development machine: a home volume, environments, mounts, credentials, and compute. Suspending it deletes its Pod but keeps its storage.',
        anchor: '#workspace',
        reference: '../../reference/crds/workspaces/workspace.md',
        guides: [{ text: 'Create a Workspace', link: '../cli/workspace.md' }],
      },
      {
        name: 'Workspace Pod',
        icon: 'i-lucide-box',
        summary: 'The Kubernetes Pod that runs a Workspace. It is replaceable: the Workspace, not the Pod, owns the home, the process records, and the Worktree claims.',
        anchor: '#workspace-pod',
      },
      {
        name: 'Runner image',
        icon: 'i-lucide-layers',
        summary: 'The container image of the Workspace Pod, with the shell, Git, and common tools. On Linux the controller injects rc-kube, so most images can be runner images.',
        anchor: '#runner-image',
        guides: [{ text: 'Operations', link: '../operate/README.md' }],
      },
      {
        name: 'Temporary Workspace',
        icon: 'i-lucide-timer',
        summary: 'What rcctl run creates without --name. rc deletes it, with the Worktrees it created, a short time after all of its processes exit.',
        anchor: '#temporary-workspace',
        guides: [{ text: 'Lifetimes', link: '../cli/workspace.md#lifetimes-and-auto-suspension' }],
      },
      {
        name: 'WorkspaceWarmPool',
        icon: 'i-lucide-flame',
        summary: 'Keeps Linux Workspace Pods and home PVCs started ahead of time. A new Workspace that names the pool claims one, and starts cold when the pool is empty.',
        anchor: '#workspacewarmpool',
        reference: '../../reference/crds/workspaces/workspace-warm-pool.md',
        guides: [{ text: 'Warm pools', link: '../operate/warm-pools.md' }],
      },
    ],
  },
  {
    id: '../environments',
    title: '../Environments',
    icon: 'i-lucide-package',
    anchor: '#environments',
    terms: [
      {
        name: 'WorkspaceEnvironment',
        icon: 'i-lucide-package-open',
        summary: 'A reusable, versioned setup that Workspaces start from: tools, dotfiles, and language runtimes. It is defined by an EnvSpec.',
        anchor: '#workspaceenvironment',
        reference: '../../reference/crds/workspaces/workspace-environment.md',
        guides: [{ text: '../Environments', link: '../environments/README.md' }],
      },
      {
        name: 'EnvSpec',
        icon: 'i-lucide-file-code',
        summary: 'The YAML file that describes an environment: packages, toolchains, files, setup steps, and shell variables. It is the source of truth; everything else can be rebuilt from it.',
        anchor: '#envspec',
        guides: [{ text: '../Environments', link: '../environments/README.md' }],
      },
      {
        name: 'Home environment',
        icon: 'i-lucide-house',
        summary: 'An environment with scope Home. It provides the runner image and the starting content of the home. A Workspace has at most one, and it is always active.',
        anchor: '#home-and-prefix-environments',
        guides: [{ text: '../Environments', link: '../environments/README.md' }],
      },
      {
        name: 'Prefix environment',
        icon: 'i-lucide-folder-tree',
        summary: 'An environment with scope Prefix, kept under /opt/rc/envs/<name> and mounted read-only. A Workspace can mount many and activate one per shell.',
        anchor: '#home-and-prefix-environments',
        guides: [{ text: '../Environments', link: '../environments/README.md' }],
      },
      {
        name: 'Revision',
        icon: 'i-lucide-git-commit-horizontal',
        summary: 'A committed state of an environment: its EnvSpec, its activation, and a cached volume. Each Workspace pins the revision it started with.',
        anchor: '#revision',
        guides: [{ text: '../Environments', link: '../environments/README.md' }],
      },
      {
        name: 'Draft',
        icon: 'i-lucide-pencil',
        summary: 'The editable copy of an environment, opened with rcctl env edit. Changes do not reach new Workspaces until you commit.',
        anchor: '#draft',
        guides: [{ text: '../Environments', link: '../environments/README.md' }],
      },
      {
        name: 'Build',
        icon: 'i-lucide-hammer',
        summary: 'Runs an EnvSpec on blank storage to make a new revision (rcctl env build).',
        anchor: '#build',
        guides: [{ text: '../Environments', link: '../environments/README.md' }],
      },
      {
        name: 'Commit',
        icon: 'i-lucide-git-commit-vertical',
        summary: 'Promotes a draft to the next revision (rcctl env commit), with an EnvSpec proposed from the files you changed.',
        anchor: '#commit',
        guides: [{ text: '../Environments', link: '../environments/README.md' }],
      },
      {
        name: 'Activation',
        icon: 'i-lucide-zap',
        summary: 'What a shell gets from an active environment: variables, PATH entries, and shell hooks.',
        anchor: '#activation',
        guides: [{ text: '../Environments', link: '../environments/README.md' }],
      },
    ],
  },
  {
    id: 'processes',
    title: 'Processes',
    icon: 'i-lucide-terminal',
    anchor: '#processes',
    terms: [
      {
        name: 'Supervisor (rc-kube)',
        icon: 'i-lucide-cpu',
        summary: 'Runs in every Workspace Pod. It starts and supervises processes, keeps their transcripts, and serves the in-Pod side of datad. A process keeps running when you disconnect.',
        anchor: '#supervisor-rc-kube',
        guides: [{ text: 'Manage processes', link: '../cli/ps.md#manage-processes' }],
      },
      {
        name: 'WorkspaceExec',
        icon: 'i-lucide-square-terminal',
        summary: 'One command that rc runs at most once in a Workspace or an environment draft. rcctl exec and rcctl run create one per command; it is deleted 10 minutes after the process finishes.',
        anchor: '#workspaceexec',
        reference: '../../reference/crds/workspaces/workspace-exec.md',
        guides: [{ text: 'Manage processes', link: '../cli/ps.md#manage-processes' }],
      },
    ],
  },
  {
    id: 'datad',
    title: 'datad',
    icon: 'i-lucide-network',
    anchor: '#datad',
    terms: [
      {
        name: 'datad',
        icon: 'i-lucide-plug',
        summary: 'rc\'s dedicated data plane for sandboxes: the Sandbox Gateway plus the envd, execd, and SSH servers that rc-kube runs in a Workspace Pod, for clients that do not use the Kubernetes API. Turn it on with spec.dataPlane.enabled.',
        anchor: '#datad',
        guides: [{ text: '../Connect', link: '../connect/README.md' }],
      },
      {
        name: 'Sandbox Gateway',
        icon: 'i-lucide-shield-check',
        summary: 'The public entry point of datad (rc-data-plane-gateway). It checks a per-Workspace access token or SSH key, then forwards the request to the Pod over mTLS.',
        anchor: '#datad',
        guides: [{ text: 'Gateway and mTLS', link: '../operate/security/sandbox-gateway.md' }],
      },
    ],
  },
  {
    id: 'devices',
    title: 'Devices',
    icon: 'i-lucide-smartphone',
    anchor: '#devices',
    terms: [
      {
        name: 'DeviceDefinition',
        icon: 'i-lucide-clipboard-list',
        summary: 'A cluster-scoped catalog entry for a supported virtual or physical device: its platform, driver, assets, and endpoints.',
        anchor: '#devices',
        reference: '../../reference/crds/devices/device-definition.md',
      },
      {
        name: 'Device',
        icon: 'i-lucide-tablet-smartphone',
        summary: 'A device instance created from a DeviceDefinition and run in its own Pod. Workspaces in the same namespace can be attached to it.',
        anchor: '#devices',
        reference: '../../reference/crds/devices/device.md',
      },
      {
        name: 'DeviceWarmPool',
        icon: 'i-lucide-thermometer',
        summary: 'Pre-booted, optionally paused Device Pods for a DeviceDefinition. A new Device can claim one to skip a cold boot.',
        anchor: '#devices',
        reference: '../../reference/crds/devices/device-warm-pool.md',
      },
    ],
  },
]
</script>

# Concepts

This page defines the resources and terms you meet when you use rc.

Every rc object is a <Kubernetes /> <KubernetesCRD>custom resource</KubernetesCRD>, so you can read and change it
with `rcctl`, `kubectl`, or any Kubernetes client. The terms here are the same
ones that `rcctl` output, CRD fields, and the rest of these docs use. For the
full field list of each resource, see [Custom resources](../../reference/crds/README.md).

<ConceptMap :groups="groups" :labels="labels" />

## Resources at a glance

Each resource name links to its generated reference page. What each resource
is, and the guide that explains it, are in the map above and the sections below.

| Resource | API group | Usually created with |
| --- | --- | --- |
| [Repository](../../reference/crds/repositories/repository.md) | `repositories` | `rcctl repo clone` |
| [RepositorySync](../../reference/crds/repositories/repository-sync.md) | `repositories` | `rcctl repo sync` |
| [Worktree](../../reference/crds/repositories/worktree.md) | `repositories` | `rcctl worktree add` |
| [Credential](../../reference/crds/configs/credential.md) | `configs` | `rcctl credentials import` |
| [AgentCredential](../../reference/crds/configs/agent-credential.md) | `configs` | `rcctl credentials import --type agent` |
| [WorkspaceEnvironment](../../reference/crds/workspaces/workspace-environment.md) | `workspaces` | `rcctl env create` |
| [Workspace](../../reference/crds/workspaces/workspace.md) | `workspaces` | `rcctl workspace create`, `rcctl run` |
| [WorkspaceExec](../../reference/crds/workspaces/workspace-exec.md) | `workspaces` | `rcctl exec`, `rcctl run` |
| [WorkspaceWarmPool](../../reference/crds/workspaces/workspace-warm-pool.md) | `workspaces` | `kubectl apply` |

Every API group ends in `.rc.ayaka.io` (for example `workspaces.rc.ayaka.io`).
rc defines 16 kinds. The others, such as
[RepositoryExec](../../reference/crds/repositories/repository-exec.md),
[WorktreeExec](../../reference/crds/repositories/worktree-exec.md),
[Actor](../../reference/crds/workspaces/actor.md),
[RuntimeDefinition](../../reference/crds/configs/runtime-definition.md), and the
[Devices](#devices) kinds, are listed in [Custom resources](../../reference/crds/README.md).

## Code: Repositories and Worktrees

```mermaid
flowchart TB
  remote["Git remote"] -- "clone, sync" --> repo["Repository<br/>parent PVC"]
  repo -- "CSI volume clone" --> wt1["Worktree<br/>child PVC"]
  repo -- "CSI volume clone" --> wt2["Worktree<br/>child PVC"]
  wt1 -- "writable mount" --> ws["Workspace<br/>/workspace/..."]
  repo -. "read-only mount" .-> ws
  class remote external
  class repo repo
  class wt1,wt2 worktree
  class ws workspace
```

### Repository

A <RcRepository /> is a named, persistent mirror of a <TechGit /> remote. rc stores it on
a <KubernetesPVC /> called the parent PVC. You do not work in the Repository directly. You
create <RcWorktree>Worktrees</RcWorktree> from it.

A Repository tracks one <RcGitRef />: a full ref or commit, or the remote's default
branch when you set none. A **<RcRepositorySync>Repository sync</RcRepositorySync>** (`rcctl repo sync`) makes the
parent PVC match the remote and that ref again. It replaces local changes in
the parent, but never touches existing Worktrees.

### Worktree

A Worktree is an independent child PVC, cloned from the Repository's parent
PVC with a <KubernetesCSIVolumeClone />. rc checks out the requested branch or ref in the
clone. The Worktree has its own complete Git repository: its branches, reflog,
stash, and files do not depend on the parent or on other Worktrees.

Ownership decides when a Worktree is deleted:

- A Worktree you add with `rcctl worktree add` is independent. Deleting
  a <RcWorkspace /> that mounts it does not delete it.
- A Worktree that a Workspace creates for itself (for example with
  `rcctl run --repo`) is owned by that Workspace and is deleted with it.
  `rcctl worktree detach` makes it independent, and `rcctl worktree adopt`
  makes an independent Worktree cascade with a Workspace.

### Workspace mount

A <RcWorkspaceMount /> connects a path under `/workspace` in a Workspace to either
a writable Worktree or a read-only Repository.

## Credentials

Credentials let <RcRepository>Repositories</RcRepository> and processes reach private systems. Each one
refers to a <KubernetesSecret /> in the same <KubernetesNamespace>namespace</KubernetesNamespace>.

| Kind | Used for | Types |
| --- | --- | --- |
| <RcCredential /> | <TechGit /> remotes and processes | `SSHPrivateKey`, `HTTPBasicAuth`, `HTTPBearerToken`, `HTTPHeaders`, and `Process` (a file and variables projected into selected processes) |
| <RcAgentCredential /> | Coding agents | One credential file per agent type. The supported agent type is `codex`. |

A process gets a credential only when you select it, for example with
`--credential` or `--agent-credential` on `rcctl workspace create`, `run`, or
`exec`. See [Import credentials](../cli/credentials.md) and
[Credentials](../operate/security/credentials.md).

## Workspaces

### Workspace

A Workspace is a named, persistent development machine. It combines:

- a writable home volume (`/home/agent` in the rc <RcRunnerImage>runner image</RcRunnerImage>);
- at most one <RcHomeEnvironment /> and any number of <RcPrefixEnvironment>Prefix environments</RcPrefixEnvironment>;
- Workspace mounts of <RcWorktree>Worktrees</RcWorktree> and <RcRepository>Repositories</RcRepository>;
- credentials; and
- compute (CPU, memory, and optionally GPUs) for any number of concurrent
  processes.

A Workspace is either running or suspended. Suspending it (`rcctl workspace
stop`, or automatically after `idleTimeout` or `maxRunDuration`) deletes
its <KubernetesPod /> but keeps its storage. Starting it again creates a new Pod with the same
home and mounts.

### Workspace Pod

The <RcWorkspacePod /> is the <Kubernetes /> Pod that runs a <RcWorkspace />. It is
replaceable: the Workspace, not its Pod, owns the home, the process records,
and the Worktree claims.

### Runner image

The runner image is the container image of the Workspace Pod. It holds the
shell, <TechGit />, certificates, system libraries, and common tools. rc publishes a
default runner at `ghcr.io/nekomeowww/rc/runner`. On <TechLinux />, the <RcManager>controller</RcManager>
injects `rc-kube` into the Pod, so most images can be runner images. See
[Operations](../operate/README.md) for the requirements of a custom image.

### Temporary Workspace

`rcctl run` without `--name` creates a <RcTemporaryWorkspace>temporary Workspace</RcTemporaryWorkspace>. rc deletes it a
short time after all of its processes exit, together with the Worktrees it
created. Named Workspaces are retained. See
[Lifetimes and auto-suspension](../cli/workspace.md#lifetimes-and-auto-suspension).

### WorkspaceWarmPool

A <RcWorkspaceWarmPool /> keeps a number of Linux Workspace Pods and home <KubernetesPVC>PVCs</KubernetesPVC>
started ahead of time. A new Workspace that names the pool claims one of them
instead of starting cold, and falls back to a cold start when the pool is
empty. See [Warm pools](../operate/warm-pools.md).

## Environments

A <RcWorkspaceEnvironment /> is a reusable setup that <RcWorkspace>Workspaces</RcWorkspace> start from: the
tools, dotfiles, and language runtimes you want in every new Workspace.
[Environments](../environments/README.md) explains how to build and use them.

```mermaid
flowchart LR
  spec["EnvSpec"] -- "Build" --> rev["Revision"]
  draft["Draft"] -- "Commit" --> rev
  rev -- "pinned by" --> ws["Workspace"]
  ws -- "shell starts" --> act["Activation"]
  class spec,draft,rev,act env
  class ws workspace
```

### WorkspaceEnvironment {#workspaceenvironment}

A WorkspaceEnvironment is the resource that holds one environment. It names
an <RcEnvSpec />, a scope (Home or Prefix), and the storage its volumes use. A
Workspace lists the environments it wants, and rc gives the Workspace a copy of
each one when it starts. Several Workspaces can share one environment.

### EnvSpec {#envspec}

The EnvSpec is a YAML file that describes an environment, much as a Dockerfile
describes an image. It lists system packages, toolchains, files to write into
the home, setup steps, and the variables and `PATH` entries that shells get.
The EnvSpec is the source of truth. Everything else that rc keeps for an
environment is a cache that rc can rebuild from it. See
[The EnvSpec is the environment](../environments/README.md#the-envspec-is-the-environment).

### Home and Prefix environments {#home-and-prefix-environments}

An environment has one of two scopes, set when you create it:

- A <RcHomeEnvironment /> provides the Workspace's runner image and the
  starting content of its home. A Workspace has at most one, and it is always
  active. The home is the Workspace's own writable copy.
- A <RcPrefixEnvironment /> keeps everything under `/opt/rc/envs/<name>` and is
  mounted read-only. A Workspace can mount any number of them, and each shell
  can activate a different one.

A common setup is one Home environment for your dotfiles and one Prefix
environment per toolchain. See
[Home and Prefix environments](../environments/README.md#home-and-prefix-environments).

### Revision {#revision}

A <RcEnvironmentRevision>Revision</RcEnvironmentRevision> is a saved state of an environment. It stores the
EnvSpec, the activation, and a volume (and, optionally, an image). Every build
or commit makes a new revision with a higher number. A Workspace pins the
revision it first used, so a newer revision never changes a running Workspace.
See [Revisions and pinning](../environments/README.md#revisions-and-pinning).

### Build {#build}

A <RcEnvironmentBuild>Build</RcEnvironmentBuild> runs an EnvSpec in a build Pod on blank storage and saves
the result as the next revision (`rcctl env build`). Use it when you write the
EnvSpec yourself. See [Create & Build](../environments/build.md).

### Draft {#draft}

A <RcEnvironmentDraft>Draft</RcEnvironmentDraft> is an editable copy of an environment. You open a shell in it
with `rcctl env edit` and set things up by hand. Changes in a draft do not
reach any Workspace until you commit them.

### Commit {#commit}

A <RcEnvironmentCommit>Commit</RcEnvironmentCommit> saves a draft as the next revision (`rcctl env commit`).
rc turns the files you changed into a proposed EnvSpec and shows it to you for
review, so a setup made by hand still ends up as a script you can rebuild. See
[Interactive Setup](../environments/capture.md).

### Activation {#activation}

An environment's <RcActivation>activation</RcActivation> is what a shell gets when the environment is
active: directories in front of `PATH`, environment variables, and shell hooks. rc computes it when it
makes a revision. The Home environment and the default Prefix environment are
always active; `enva shell <name>` and `enva run <name>` switch Prefix
environments per shell. See [Activation and `enva`](../environments/README.md#activation-and-enva).

## Processes

### Supervisor (`rc-kube`)

`rc-kube` runs inside every <RcWorkspacePod />. It starts and supervises processes,
keeps their transcripts (their recorded output), runs resident services, and
serves the in-Pod side of <RcDatad />. Because the supervisor, not your terminal, owns each
process, a process keeps running when you disconnect. You can attach to it
again or read its transcript with `rcctl attach` and `rcctl logs`.

### WorkspaceExec

A <RcWorkspaceExec /> is one command that rc runs in a <RcWorkspace />, or in
an <RcEnvironmentDraft>environment draft</RcEnvironmentDraft>. `rcctl exec` and `rcctl run` create one for each command.
rc runs it at most once. It can use a terminal, attach to your terminal, or
run detached.

A WorkspaceExec resource is deleted 10 minutes after its process finishes. The
supervisor keeps the process record and transcript longer, as set by the
Workspace's `spec.executionRetention`. See
[Manage processes](../cli/ps.md#manage-processes).

## datad {#datad}

rc has a dedicated component for sandbox traffic, called <RcDatad />. It is the data plane
of sandboxes: it carries the requests of clients that do not use the Kubernetes
API, such as <TechE2B /> and <TechOpenSandbox /> SDKs and SSH clients.
datad has two parts:

- The <RcSandboxGateway /> (`rc-data-plane-gateway`) runs next to the manager.
  It is the public entry point that clients connect to.
- The servers that `rc-kube` runs in each <RcWorkspacePod />. They serve the
  sandbox protocols.

The in-Pod servers are optional. Each one listens on its own port:

| Endpoint | Port | Protocol |
| --- | --- | --- |
| `envd` | `49983` | <TechE2B /> `envd` (HTTP, ConnectRPC, and WebSocket) |
| `execd` | `44772` | <TechOpenSandbox /> `execd` (HTTP and WebSocket) |
| SSH | `2222` | <TechSSH>OpenSSH</TechSSH> |

```mermaid
flowchart LR
  client["SDK or SSH client"] -- "access token or SSH key" --> gw["rc-data-plane-gateway"]
  gw -- "mTLS" --> kube["rc-kube<br/>envd, execd, SSH"]
  subgraph pod["Workspace Pod"]
    kube
  end
  class client client
  class gw gateway
  class kube workspace
```

You turn the in-Pod servers on per <RcWorkspace /> with `spec.dataPlane.enabled`.
Clients reach them through the Sandbox Gateway, which checks a per-Workspace access token
(or an SSH key) and forwards the request to the <KubernetesPod /> over mTLS. See
[Connect to a Workspace](../connect/README.md) and
[Sandbox Gateway and mTLS](../operate/security/sandbox-gateway.md).

## Devices {#devices}

A <RcDevice /> is a managed device instance, such as an iOS simulator, that runs in
its own <KubernetesPod /> next to <RcWorkspace>Workspaces</RcWorkspace>. Devices are an **experimental** feature with a
`v1alpha1` API in the `devices.rc.ayaka.io` group. Today rc runs iOS
simulators with the `x86Sim` driver, which uses rootless `x86sim` and needs
no <TechKVM />. <TechAndroid /> emulators, QEMU <TechLinux /> virtual machines, and <TechRaspberryPi />
targets are still **proposed**: the API accepts their drivers, but rc does
not run them yet. See [Devices](../deploy/targets/devices.md#devices) and the
[Device runtime design](../../../../design/device-runtime.md).

| Kind | What it is |
| --- | --- |
| [DeviceDefinition](../../reference/crds/devices/device-definition.md) | A cluster-scoped catalog entry for a supported virtual or physical device: its platform, driver, read-only assets, and endpoints. |
| [Device](../../reference/crds/devices/device.md) | A device instance created from a <RcDeviceDefinition /> and run in its own Pod. Workspaces in the same <KubernetesNamespace>namespace</KubernetesNamespace> can be attached to it. |
| [DeviceWarmPool](../../reference/crds/devices/device-warm-pool.md) | Pre-booted, optionally paused Device Pods that a new Device can claim to skip a cold boot. |

## Next steps

- [Quick start](quick-start.md): use these resources in a few commands.
- [Command Line Interface](../cli/README.md): the commands for each resource.
- [Environments](../environments/README.md): build and share environments.
- [Terms and concepts](../../../../TERMS_AND_CONCEPTS.md): the full contributor vocabulary.
