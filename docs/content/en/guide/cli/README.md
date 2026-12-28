# Command Line Interface

`rcctl` is the command line client of rc. This page shows how to install it,
how it picks a cluster and a namespace, and what each command group does. Every
flag of every command is in the [`rcctl` reference](../../reference/cli/rcctl.md).

`rcctl` runs on your machine. It talks to the <Kubernetes /> API with your
kubeconfig, so it works wherever `kubectl` works, and it needs no extra server.
It creates and reads rc resources (<RcRepository>Repositories</RcRepository>, <RcWorktree>Worktrees</RcWorktree>, <RcWorkspace>Workspaces</RcWorkspace>, and so
on), and reaches running Workspaces through <KubernetesPod /> exec. If you are new to rc,
start with the [Quick start](../get-started/quick-start.md) and the [Concepts](../get-started/concepts.md).

## Install {#install}

With Homebrew on <TechMacOS /> or <TechLinux />:

```sh
brew install --cask nekomeowww/rc/rcctl
```

Homebrew adds the `nekomeowww/rc` tap when you give the full cask name. Each
stable release updates the cask.

Or download a signed release archive for macOS, Linux, or <TechWindows /> from
[GitHub Releases](https://github.com/nekomeowww/rc/releases), or build from
source:

```sh
go install github.com/nekomeowww/rc/cmd/rcctl@latest
```

Use the `rcctl` of the rc release that your cluster runs. To install rc itself
on a cluster, see [Installation](../deploy/installation.md).

## Usage {#usage}

```text
rcctl [command] [flags]
```

- `rcctl help COMMAND` or `rcctl COMMAND --help` prints the usage of a command.
- `rcctl completion bash|zsh|fish|powershell` prints a shell completion
  script. See [`rcctl completion`](../../reference/cli/rcctl.md#rcctl-completion).
- The examples in this section use the <KubernetesNamespace>namespace</KubernetesNamespace> `development`, the <KubernetesStorageClass />
  `csi-hostpath-sc`, and the <RcRunnerImage>runner image</RcRunnerImage>
  `ghcr.io/nekomeowww/rc/runner:<version>`. Replace them with your own.

## Choose the cluster and namespace {#choose-the-cluster-and-namespace}

Every command accepts these global flags
([reference](../../reference/cli/rcctl.md#rcctl-global-flags)):

| Flag | Meaning |
| --- | --- |
| `--kubeconfig` | Path to the kubeconfig file |
| `--context` | Name of the kubeconfig context |
| `--namespace`, `-n` | <KubernetesNamespace /> of the request |

`rcctl` loads its <Kubernetes /> configuration in this order
([`internal/rcctl/kubeconfig/flags.go`](../../../../../internal/rcctl/kubeconfig/flags.go)):

1. Without `--kubeconfig` and `--context`, inside a <KubernetesPod />: the
   in-cluster <KubernetesServiceAccount />. The namespace is `-n`, or else the Pod's own namespace.
2. Otherwise: `--kubeconfig`, then `KUBECONFIG`, then `~/.kube/config`, the
   same rules as `kubectl`. An explicit `--kubeconfig` that fails to load is
   an error; `rcctl` does not fall back to another cluster.
3. The namespace is `-n`, or else the namespace of the kubeconfig context, or
   else `default`.

```sh
rcctl --context kind-rc-dev -n development repo list
```

### Saved defaults {#saved-defaults}

`rcctl workspace default NAME` and `rcctl env default NAME` save a
default <RcWorkspace /> or <RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment> for the current context and namespace. Commands such
as `workspace mount` then work without `--workspace`. The defaults are stored
in `rc/config.yaml` under your user configuration directory (<TechGo />
`os.UserConfigDir`, for example `$XDG_CONFIG_HOME` on Linux).

## Output {#output}

List commands print compact tables that fit your terminal width. Pass
`-o wide` for more columns, or `-o json` / `-o yaml` for the complete
resources. `inspect`, `workspace get`, `env get`, `repo get`, and
`worktree get` show full detail views.

## Commands {#commands}

`rcctl --help` lists the commands in groups. Each page below covers one group:

<Cards min="15rem">

<Card icon="i-lucide-key-round" title="rcctl credentials" link="credentials.md" kind="Credential">

Import GitHub, agent, and process credentials.

</Card>

<Card icon="i-lucide-git-branch" title="rcctl repo" link="repo.md" kind="Repository">

Clone, sync, and run commands in Repository mirrors.

</Card>

<Card icon="i-lucide-git-fork" title="rcctl worktree" link="worktree.md" kind="Worktree">

Create independent Git checkouts from a Repository.

</Card>

<Card icon="i-lucide-layers" title="rcctl env" link="env.md" kind="Environment">

Create, build, edit, and commit reusable Environments.

</Card>

<Card icon="i-lucide-box" title="rcctl workspace" link="workspace.md" kind="Workspace">

Create persistent Workspaces, mount Worktrees, and set lifetimes.

</Card>

<Card icon="i-lucide-play" title="rcctl run & exec" link="run-and-exec.md" kind="Execution">

Run commands in a new or an existing Workspace.

</Card>

<Card icon="i-lucide-list-tree" title="rcctl ps" link="ps.md" kind="Execution">

List, attach to, and stop supervised processes, and copy files.

</Card>

<Card icon="i-lucide-smartphone" title="rcctl devices" link="devices.md" kind="Device">

Create and control simulators, emulators, and other Devices.

</Card>

<Card icon="i-lucide-stethoscope" title="rcctl doctor" link="doctor.md" kind="Other">

Audit a namespace or a cluster before an upgrade.

</Card>

</Cards>

`rcctl completion` and `rcctl help` are described in [Usage](#usage).

## Next steps {#next-steps}

- [Protocols & SDKs](../connect/README.md): reach <RcWorkspace>Workspaces</RcWorkspace> without the <Kubernetes /> API.
