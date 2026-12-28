# Command Line Interface

Manage `rc` resources and connect to running <RcWorkspace>Workspaces</RcWorkspace> straight from your terminal with <Rcctl />. It talks directly to the <Kubernetes /> API through your kubeconfig—anywhere <KubernetesKubectl /> works, `rcctl` works without an extra server—and reaches running Workspaces over <KubernetesPod /> exec.

New to `rc`? Start with the [Quick start](../get-started/quick-start.md) and [Concepts](../get-started/concepts.md). For every flag on every subcommand, see the [`rcctl` reference](../../reference/cli/rcctl.md).

## Install {#install}

Install with Homebrew on <TechMacOS /> or <TechLinux /> (passing the full cask name automatically adds the `nekomeowww/rc` tap, which tracks each stable release):

```sh
brew install --cask nekomeowww/rc/rcctl
```

You can also download signed release archives for macOS, Linux, or <TechWindows /> from [GitHub Releases](https://github.com/nekomeowww/rc/releases), or build from source:

```sh
go install github.com/nekomeowww/rc/cmd/rcctl@latest
```

Keep `rcctl` on the same release as your cluster. To deploy `rc` itself, see [Installation](../deploy/installation.md).

## Usage {#usage}

```text
rcctl [command] [flags]
```

- Run `rcctl help COMMAND` or `rcctl COMMAND --help` for inline command help.
- Generate shell completions with `rcctl completion bash|zsh|fish|powershell` ([`rcctl completion`](../../reference/cli/rcctl.md#rcctl-completion)).
- Examples across this section use the <KubernetesNamespace>namespace</KubernetesNamespace> `development`, the <KubernetesStorageClass /> `csi-hostpath-sc`, and the <RcRunnerImage>runner image</RcRunnerImage> `ghcr.io/nekomeowww/rc/runner:<version>`—substitute your own values.

## Choose the cluster and namespace {#choose-the-cluster-and-namespace}

Every command accepts three global flags ([global flags reference](../../reference/cli/rcctl.md#rcctl-global-flags)):

| Flag | Meaning |
| --- | --- |
| `--kubeconfig` | Path to the kubeconfig file |
| `--context` | Name of the kubeconfig context |
| `--namespace`, `-n` | <KubernetesNamespace /> of the request |

Configuration resolves in the following order ([`internal/rcctl/kubeconfig/flags.go`](../../../../../internal/rcctl/kubeconfig/flags.go)):

1. **In-cluster**: inside a <KubernetesPod /> with neither `--kubeconfig` nor `--context`, `rcctl` uses the Pod's <KubernetesServiceAccount /> and defaults to the Pod's namespace unless `-n` is set.
2. **Kubeconfig**: otherwise, it checks `--kubeconfig`, `KUBECONFIG`, and `~/.kube/config` in the same order as `kubectl`. An explicit `--kubeconfig` that fails to load returns an error rather than falling back to another cluster.
3. **Namespace**: `-n` takes precedence, then the kubeconfig context's namespace, and finally `default`.

```sh
rcctl --context kind-rc-dev -n development repo list
```

### Saved defaults {#saved-defaults}

Save a default <RcWorkspace /> or <RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment> for the active context and namespace so commands such as `workspace mount` work without repeating `--workspace`:

- `rcctl workspace default NAME`
- `rcctl env default NAME`

Defaults are stored in `rc/config.yaml` under your user configuration directory (<TechGo /> `os.UserConfigDir`, such as `$XDG_CONFIG_HOME` on Linux).

## Output {#output}

- List commands render compact tables sized to your terminal width.
- Pass `-o wide` for additional columns, or `-o json` / `-o yaml` for complete resource manifests.
- Use `inspect`, `workspace get`, `env get`, `repo get`, and `worktree get` for full detail views.

## Commands {#commands}

Commands are grouped by resource and workflow, matching `rcctl --help`:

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

For `rcctl completion` and `rcctl help`, see [Usage](#usage).

## Next steps {#next-steps}

- [Protocols & SDKs](../connect/README.md): reach <RcWorkspace>Workspaces</RcWorkspace> without talking to the <Kubernetes /> API.
