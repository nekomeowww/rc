<script setup lang="ts">
import type { ConceptGroup, ConceptMapLabels } from '../../../../.vitepress/components/concepts/types'

import ConceptMap from '../../../../.vitepress/components/concepts/ConceptMap.vue'

const labels: ConceptMapLabels = {
  total: 'concepts across {groups} layers',
  count: '{count} terms',
  onPage: 'On this page',
  reference: 'Reference',
  proposed: 'Proposed',
  close: 'Close',
  hint: 'Hover, focus, or tap any term for a summary.',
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
        summary: 'Persistent Git remote mirror on a parent PVC tracking one ref; spawn Worktrees rather than editing directly.',
        anchor: '#repository',
        reference: '../../reference/crds/repositories/repository.md',
        guides: [{ text: 'Mirror and sync', link: '../cli/repo.md' }],
      },
      {
        name: 'RepositorySync',
        icon: 'i-lucide-refresh-cw',
        summary: 'One-shot sync realigning a Repository parent PVC with its remote without touching existing Worktrees.',
        anchor: '#repository',
        reference: '../../reference/crds/repositories/repository-sync.md',
        guides: [{ text: 'Mirror and sync', link: '../cli/repo.md' }],
      },
      {
        name: 'Worktree',
        icon: 'i-lucide-git-branch',
        summary: 'Independent child PVC cloned via CSI from a Repository with its own Git state; ownership governs cascading deletes.',
        anchor: '#worktree',
        reference: '../../reference/crds/repositories/worktree.md',
        guides: [{ text: 'Create a Worktree', link: '../cli/worktree.md' }],
      },
      {
        name: 'Workspace mount',
        icon: 'i-lucide-folder-input',
        summary: 'Maps a /workspace path to a writable Worktree or read-only Repository.',
        anchor: '#workspace-mount',
        guides: [{ text: 'Mount Worktrees', link: '../cli/workspace.md#mount-worktrees' }],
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
        summary: 'Durable dev machine combining home storage, environments, mounts, credentials, and compute; suspending removes only the Pod.',
        anchor: '#workspace',
        reference: '../../reference/crds/workspaces/workspace.md',
        guides: [{ text: 'Create a Workspace', link: '../cli/workspace.md' }],
      },
      {
        name: 'Workspace Pod',
        icon: 'i-lucide-box',
        summary: 'Replaceable Pod running a Workspace; home PVC, process records, and Worktree claims stay on the Workspace.',
        anchor: '#workspace-pod',
      },
      {
        name: 'Runner image',
        icon: 'i-lucide-layers',
        summary: 'Container image supplying shell, Git, and base tools; rc-kube is auto-injected on Linux.',
        anchor: '#runner-image',
        guides: [{ text: 'Operations', link: '../operate/README.md' }],
      },
      {
        name: 'Temporary Workspace',
        icon: 'i-lucide-timer',
        summary: 'Unnamed Workspace from rcctl run without --name; auto-deleted with its owned Worktrees after processes exit.',
        anchor: '#temporary-workspace',
        guides: [{ text: 'Lifetimes', link: '../cli/workspace.md#lifetimes-and-auto-suspension' }],
      },
      {
        name: 'WorkspaceWarmPool',
        icon: 'i-lucide-flame',
        summary: 'Pre-started Linux Workspace Pods and home PVCs claimed by new Workspaces to skip cold starts.',
        anchor: '#workspacewarmpool',
        reference: '../../reference/crds/workspaces/workspace-warm-pool.md',
        guides: [{ text: 'Warm pools', link: '../operate/warm-pools.md' }],
      },
    ],
  },
  {
    id: 'environments',
    title: 'Environments',
    icon: 'i-lucide-package',
    anchor: '#environments',
    terms: [
      {
        name: 'WorkspaceEnvironment',
        icon: 'i-lucide-package-open',
        summary: 'Reusable, versioned setup of tools, dotfiles, and runtimes defined by an EnvSpec.',
        anchor: '#workspaceenvironment',
        reference: '../../reference/crds/workspaces/workspace-environment.md',
        guides: [{ text: 'Environments', link: '../environments/README.md' }],
      },
      {
        name: 'EnvSpec',
        icon: 'i-lucide-file-code',
        summary: 'Declarative YAML source of truth for packages, toolchains, files, setup steps, and shell variables.',
        anchor: '#envspec',
        guides: [{ text: 'Environments', link: '../environments/README.md' }],
      },
      {
        name: 'Home environment',
        icon: 'i-lucide-house',
        summary: 'Sets the runner image and initial home contents; at most one per Workspace, always active.',
        anchor: '#home-and-prefix-environments',
        guides: [{ text: 'Environments', link: '../environments/README.md' }],
      },
      {
        name: 'Prefix environment',
        icon: 'i-lucide-folder-tree',
        summary: 'Mounted read-only under /opt/rc/envs/<name>; mount many and activate per shell.',
        anchor: '#home-and-prefix-environments',
        guides: [{ text: 'Environments', link: '../environments/README.md' }],
      },
      {
        name: 'Revision',
        icon: 'i-lucide-git-commit-horizontal',
        summary: 'Immutable snapshot (EnvSpec, activation, cached volume) pinned by each Workspace at start.',
        anchor: '#revision',
        guides: [{ text: 'Environments', link: '../environments/README.md' }],
      },
      {
        name: 'Draft',
        icon: 'i-lucide-pencil',
        summary: 'Isolated editable copy opened with rcctl env edit; local until committed.',
        anchor: '#draft',
        guides: [{ text: 'Environments', link: '../environments/README.md' }],
      },
      {
        name: 'Build',
        icon: 'i-lucide-hammer',
        summary: 'Runs an EnvSpec on clean storage in a build Pod to create the next revision (rcctl env build).',
        anchor: '#build',
        guides: [{ text: 'Environments', link: '../environments/README.md' }],
      },
      {
        name: 'Commit',
        icon: 'i-lucide-git-commit-vertical',
        summary: 'Promotes a draft to the next revision (rcctl env commit) and proposes an EnvSpec from changed files.',
        anchor: '#commit',
        guides: [{ text: 'Environments', link: '../environments/README.md' }],
      },
      {
        name: 'Activation',
        icon: 'i-lucide-zap',
        summary: 'PATH prefixes, environment variables, and shell hooks applied when an environment is active.',
        anchor: '#activation',
        guides: [{ text: 'Environments', link: '../environments/README.md' }],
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
        summary: 'Opt-in Git or process credential backed by a same-namespace Secret, selected via --credential.',
        anchor: '#credentials',
        reference: '../../reference/crds/configs/credential.md',
        guides: [{ text: 'Credentials', link: '../operate/security/credentials.md' }],
      },
      {
        name: 'AgentCredential',
        icon: 'i-lucide-bot',
        summary: 'Opt-in credential file for a coding agent (such as Codex auth.json), selected via --agent-credential.',
        anchor: '#credentials',
        reference: '../../reference/crds/configs/agent-credential.md',
        guides: [{ text: 'Credentials', link: '../operate/security/credentials.md' }],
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
        summary: 'In-Pod daemon owning processes, transcripts, resident services, and Pod-side datad across disconnects.',
        anchor: '#supervisor-rc-kube',
        guides: [{ text: 'Manage processes', link: '../cli/ps.md#manage-processes' }],
      },
      {
        name: 'WorkspaceExec',
        icon: 'i-lucide-square-terminal',
        summary: 'At-most-once command created by rcctl exec or rcctl run; deleted 10 minutes after completion.',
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
        summary: 'Sandbox data plane (Gateway + Pod-side envd, execd, SSH) for non-K8s clients, enabled via spec.dataPlane.enabled.',
        anchor: '#datad',
        guides: [{ text: 'Connect', link: '../connect/README.md' }],
      },
      {
        name: 'Sandbox Gateway',
        icon: 'i-lucide-shield-check',
        summary: 'Public ingress (rc-data-plane-gateway) authenticating tokens or SSH keys and forwarding over mTLS.',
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
        summary: 'Cluster-scoped catalog entry defining platform, driver, read-only assets, and endpoints.',
        anchor: '#devices',
        reference: '../../reference/crds/devices/device-definition.md',
      },
      {
        name: 'Device',
        icon: 'i-lucide-tablet-smartphone',
        summary: 'Experimental device instance in its own Pod, attachable by same-namespace Workspaces.',
        anchor: '#devices',
        reference: '../../reference/crds/devices/device.md',
      },
      {
        name: 'DeviceWarmPool',
        icon: 'i-lucide-thermometer',
        summary: 'Pre-booted, optionally paused Device Pods claimed by new Devices to skip cold boots.',
        anchor: '#devices',
        reference: '../../reference/crds/devices/device-warm-pool.md',
      },
    ],
  },
]
</script>

# Concepts

Everything in rc is a <Kubernetes /> <KubernetesCRD>custom resource</KubernetesCRD>, manageable with <Rcctl />, <KubernetesKubectl />, or any Kubernetes client. For day-to-day work, you only need four layers:

- **Code**: persistent <TechGit /> mirrors (<RcRepository>Repositories</RcRepository>) and fast, isolated checkouts (<RcWorktree>Worktrees</RcWorktree>)
- **Workspaces**: durable <RcWorkspace>Workspaces</RcWorkspace> on replaceable <KubernetesPod>Pods</KubernetesPod>
- **Environments**: reusable, versioned toolchains and dotfiles (<RcWorkspaceEnvironment>WorkspaceEnvironments</RcWorkspaceEnvironment>)
- **Credentials**: opt-in <KubernetesSecret>Secrets</KubernetesSecret> (<RcCredential />, <RcAgentCredential />) projected only on request

Platform and internal topics—process supervision (<RcKube />), warm pools (<RcWorkspaceWarmPool />), the sandbox data plane (<RcDatad />), and experimental <RcDevice>Devices</RcDevice>—are grouped in the second half of this page for when you need them.

<ConceptMap :groups="groups" :labels="labels" />

## Resources at a glance {#resources-at-a-glance}

| Resource | API group | Usually created with | Tier |
| --- | --- | --- | --- |
| [Repository](../../reference/crds/repositories/repository.md) | `repositories` | `rcctl repo clone` | Everyday |
| [RepositorySync](../../reference/crds/repositories/repository-sync.md) | `repositories` | `rcctl repo sync` | Everyday |
| [Worktree](../../reference/crds/repositories/worktree.md) | `repositories` | `rcctl worktree add` | Everyday |
| [Workspace](../../reference/crds/workspaces/workspace.md) | `workspaces` | `rcctl workspace create`, `rcctl run` | Everyday |
| [WorkspaceEnvironment](../../reference/crds/workspaces/workspace-environment.md) | `workspaces` | `rcctl env create` | Everyday |
| [Credential](../../reference/crds/configs/credential.md) | `configs` | `rcctl credentials import` | Everyday |
| [AgentCredential](../../reference/crds/configs/agent-credential.md) | `configs` | `rcctl credentials import --type agent` | Everyday |
| [WorkspaceExec](../../reference/crds/workspaces/workspace-exec.md) | `workspaces` | `rcctl exec`, `rcctl run` | Internal |
| [WorkspaceWarmPool](../../reference/crds/workspaces/workspace-warm-pool.md) | `workspaces` | `kubectl apply` | Platform |

All API groups end in `.rc.ayaka.io` (e.g. `workspaces.rc.ayaka.io`). The remaining 7 of rc's 16 <KubernetesCRD>CRDs</KubernetesCRD>—[RepositoryExec](../../reference/crds/repositories/repository-exec.md), [WorktreeExec](../../reference/crds/repositories/worktree-exec.md), [Actor](../../reference/crds/workspaces/actor.md), [RuntimeDefinition](../../reference/crds/configs/runtime-definition.md), and [Devices](#devices)—are listed in [Custom resources](../../reference/crds/README.md).

## Code: Repositories and Worktrees {#code-repositories-and-worktrees}

rc keeps one <TechGit /> mirror per remote (a parent <KubernetesPVC />) and clones writable checkouts from it via <KubernetesCSIVolumeClone />, so new branches spin up in seconds without re-fetching from the remote and stay isolated across concurrent agents.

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

### Repository {#repository}

A <RcRepository /> mirrors a <TechGit /> remote on a parent PersistentVolumeClaim (<KubernetesPVC />). Do not edit it directly; create <RcWorktree>Worktrees</RcWorktree> or mount it read-only.

- **Tracked ref**: tracks one <RcGitRef />, commit SHA, or the remote's default branch if omitted.
- **Syncing (<RcRepositorySync />)**: `rcctl repo sync` runs a one-shot sync against the remote and tracked ref.
- **Isolation**: syncing replaces local changes on the parent PVC and never touches existing Worktrees.

### Worktree {#worktree}

A <RcWorktree /> is an independent child <KubernetesPVC /> cloned from a <RcRepository /> via <KubernetesCSIVolumeClone /> and checked out to the requested branch or ref.

- **Full Git isolation**: own branches, reflog, stash, and working tree—isolated from the parent PVC and sibling Worktrees.
- **Independent** (`rcctl worktree add`): survives <RcWorkspace /> deletion.
- **Owned** (e.g. `rcctl run --repo`): deleted with its Workspace.
- **Change ownership**: `rcctl worktree detach` (to independent) or `rcctl worktree adopt` (bind to a Workspace).

### Workspace mount {#workspace-mount}

A <RcWorkspaceMount /> attaches a writable <RcWorktree /> or read-only <RcRepository /> under `/workspace`. A <RcWorkspace /> can mount multiple at once.

See [Repositories](../cli/repo.md) and [Worktrees](../cli/worktree.md).

## Workspaces {#workspaces}

### Workspace {#workspace}

A <RcWorkspace /> bundles a dev session into one resource:

- **Home volume**: writable <KubernetesPVC /> (`/home/agent` in the default <RcRunnerImage>runner image</RcRunnerImage>)
- **Environments**: up to one <RcHomeEnvironment /> and any number of <RcPrefixEnvironment>Prefix environments</RcPrefixEnvironment>
- **Mounts**: <RcWorktree>Worktrees</RcWorktree> and <RcRepository>Repositories</RcRepository> under `/workspace`
- **Credentials**: explicitly selected <KubernetesSecret>Secrets</KubernetesSecret>
- **Compute**: CPU, memory, and optional GPUs shared across concurrent processes

States:

- **Running**: backed by an active <RcWorkspacePod />.
- **Suspended**: deletes the <KubernetesPod /> while keeping storage intact (`rcctl workspace stop`, `idleTimeout`, or `maxRunDuration`). Restarting attaches a fresh Pod to the same volume and mounts.

### Workspace Pod {#workspace-pod}

A <RcWorkspacePod /> is the ephemeral, replaceable <KubernetesPod /> running a <RcWorkspace />. Home <KubernetesPVC />, process records, and <RcWorktree /> claims belong to the Workspace.

### Runner image {#runner-image}

A <RcRunnerImage /> supplies shell, <TechGit />, CA certificates, system libraries, and base tools:

- **Default**: `ghcr.io/nekomeowww/rc/runner`
- **<TechLinux /> auto-injection**: controller injects <RcKube /> at startup, so standard images work unmodified

### Temporary Workspace {#temporary-workspace}

Running `rcctl run` without `--name` creates a <RcTemporaryWorkspace />. Auto-deleted—with any <RcWorktree>Worktrees</RcWorktree> it created—shortly after all processes exit; named <RcWorkspace>Workspaces</RcWorkspace> persist until deleted.

See [Workspaces](../cli/workspace.md) and [Operations](../operate/README.md).

## Environments {#environments}

Package toolchains, dotfiles, and runtimes once and share them across <RcWorkspace>Workspaces</RcWorkspace> via immutable <RcEnvironmentRevision>revisions</RcEnvironmentRevision>—no image rebuilds per tweak.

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

A <RcWorkspaceEnvironment /> owns one reusable environment—binding an <RcEnvSpec />, scope (`Home` or `Prefix`), and cache volume config. Any number of <RcWorkspace>Workspaces</RcWorkspace> can share it; each gets a copy on start.

### EnvSpec {#envspec}

An <RcEnvSpec /> is the declarative YAML definition of an environment (like a Dockerfile):

- **Declares**: system packages, toolchains, home files, setup commands, env vars, and `PATH` entries
- **Source of truth**: every cached volume and artifact can be rebuilt from it

### Home and Prefix environments {#home-and-prefix-environments}

Chosen at creation time:

- **<RcHomeEnvironment />**: sets the <RcRunnerImage>runner image</RcRunnerImage> and initial home contents; at most one per <RcWorkspace />, always active, materialized as a writable home volume.
- **<RcPrefixEnvironment />**: installs under `/opt/rc/envs/<name>`, mounted read-only; mount many and activate per shell.

Common pattern: one Home environment for dotfiles plus one Prefix environment per language toolchain.

### Revision {#revision}

Each <RcEnvironmentRevision>Revision</RcEnvironmentRevision> is an immutable, numbered snapshot holding the <RcEnvSpec />, <RcActivation>activation</RcActivation> metadata, cached volume, and optional image. Each build or commit increments the number; <RcWorkspace>Workspaces</RcWorkspace> pin their starting revision so updates never disrupt running ones.

### Build {#build}

Running `rcctl env build` runs a <RcEnvironmentBuild>Build</RcEnvironmentBuild> from an <RcEnvSpec /> on clean storage in a build <KubernetesPod /> to produce the next revision.

### Draft {#draft}

Running `rcctl env edit` opens a <RcEnvironmentDraft>Draft</RcEnvironmentDraft>—an isolated, editable copy with a live shell; changes stay local until committed.

### Commit {#commit}

Running `rcctl env commit` performs a <RcEnvironmentCommit>Commit</RcEnvironmentCommit>, promoting a draft to the next revision and proposing an <RcEnvSpec /> from changed files for review.

### Activation {#activation}

Environment <RcActivation /> applies `PATH` prefixes, env vars, and shell hooks (computed at revision creation):

- **Automatic**: <RcHomeEnvironment /> and default <RcPrefixEnvironment /> activate in every shell.
- **Per shell**: switch Prefix environments via <RcEnva /> (`enva shell <name>` or `enva run <name>`).

See [Environments](../environments/README.md), [Create & Build](../environments/build.md), and [Interactive Setup](../environments/capture.md).

## Credentials {#credentials}

Authenticate <RcRepository>Repositories</RcRepository> and processes with private <TechGit /> remotes, APIs, and coding agents without baking secrets into images or <RcEnvSpec>EnvSpecs</RcEnvSpec>.

| Kind | Used for | Types |
| --- | --- | --- |
| [Credential](../../reference/crds/configs/credential.md) | Git remotes and processes | `SSHPrivateKey`, `HTTPBasicAuth`, `HTTPBearerToken`, `HTTPHeaders`, `Process` (projects a file and env vars into selected processes) |
| [AgentCredential](../../reference/crds/configs/agent-credential.md) | Coding agents | One credential file per agent type (currently `codex`) |

- **Same-namespace <KubernetesSecret />**: every credential references a <KubernetesSecret /> in the same <KubernetesNamespace />.
- **Opt-in only**: injected only when explicitly selected (<RcCredential /> via `--credential` or <RcAgentCredential /> via `--agent-credential` on `rcctl workspace create`, `rcctl run`, or `rcctl exec`).

See [Import credentials](../cli/credentials.md) and [Credentials](../operate/security/credentials.md).

---

> [!NOTE]
> **Platform, integration, and internal concepts** — The sections below cover in-Pod process supervision, warm pools, the sandbox data plane, and experimental devices. Most day-to-day users can skip them on a first read and return when operating a cluster or integrating external SDKs.

## Processes {#processes}

Unlike <KubernetesKubectl>kubectl exec</KubernetesKubectl>, rc processes outlive client connections.

### Supervisor (`rc-kube`) {#supervisor-rc-kube}

The <RcKube /> daemon runs inside every <RcWorkspacePod />:

- **Process ownership**: starts and monitors commands so they survive disconnects
- **Transcripts**: records output for `rcctl attach` and `rcctl logs`
- **Services & `datad`**: runs resident services and hosts Pod-side <RcDatad /> servers

### WorkspaceExec {#workspaceexec}

A <RcWorkspaceExec /> represents one at-most-once command run in a <RcWorkspace /> or <RcEnvironmentDraft>environment draft</RcEnvironmentDraft>:

- **Per command**: created by `rcctl exec` and `rcctl run` (PTY, interactive attach, or detached)
- **Resource GC**: deleted 10 minutes after exit
- **Transcript retention**: retained longer by <RcKube /> per `spec.executionRetention`

See [Manage processes](../cli/ps.md#manage-processes).

## WorkspaceWarmPool {#workspacewarmpool}

A <RcWorkspaceWarmPool /> keeps pre-started <TechLinux /> <RcWorkspacePod>Workspace Pods</RcWorkspacePod> and home <KubernetesPVC>PVCs</KubernetesPVC> ready to claim, skipping cold starts; falls back to cold start when empty.

See [Warm pools](../operate/warm-pools.md).

## Sandbox data plane (`datad`) {#datad}

Dedicated data plane (<RcDatad />) for clients outside the <Kubernetes /> API (<TechE2B /> SDKs, <TechOpenSandbox /> SDKs, standard <TechSSH />):

- **<RcSandboxGateway /> (`rc-data-plane-gateway`)**: public ingress alongside the controller manager; authenticates per-Workspace access tokens or <TechSSH /> keys and forwards over mTLS.
- **In-Pod servers (<RcKube />)**: terminate sandbox protocols per <RcWorkspacePod />; off by default, enabled via `spec.dataPlane.enabled`.

| Endpoint | Port | Protocol |
| --- | --- | --- |
| `envd` | `49983` | E2B `envd` (HTTP, ConnectRPC, WebSocket) |
| `execd` | `44772` | OpenSandbox `execd` (HTTP, WebSocket) |
| SSH | `2222` | OpenSSH |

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

See [Connect to a Workspace](../connect/README.md) and [Sandbox Gateway and mTLS](../operate/security/sandbox-gateway.md).

## Devices {#devices}

**Experimental** (`v1alpha1`, `devices.rc.ayaka.io`)—runs managed <RcDevice>Device</RcDevice> targets (such as mobile simulators) in dedicated <KubernetesPod>Pods</KubernetesPod> alongside <RcWorkspace>Workspaces</RcWorkspace>:

- **Supported now**: iOS simulators via `x86Sim` (rootless <TechX86sim />, no <TechKVM />).
- **Proposed**: <TechAndroid /> emulators, QEMU <TechLinux /> VMs, and <TechRaspberryPi /> targets (schemas accepted; execution not yet implemented).

| Kind | What it is |
| --- | --- |
| [DeviceDefinition](../../reference/crds/devices/device-definition.md) | Cluster-scoped catalog entry: platform, driver, read-only assets, and endpoints. |
| [Device](../../reference/crds/devices/device.md) | Device instance in its own Pod; attachable by same-namespace Workspaces. |
| [DeviceWarmPool](../../reference/crds/devices/device-warm-pool.md) | Pre-booted, optionally paused Device Pods claimed to skip cold boots. |

See [Devices](../deploy/targets/devices.md#devices) and [Device runtime design](../../../../design/device-runtime.md).

## Next steps {#next-steps}

- [Quick start](quick-start.md): create a Repository, Worktree, and Workspace in a few commands.
- [Command Line Interface](../cli/README.md): CLI reference for each resource.
- [Environments](../environments/README.md): build, edit, and share reusable environments.
- [Terms and concepts](../../../../TERMS_AND_CONCEPTS.md): complete contributor vocabulary.
