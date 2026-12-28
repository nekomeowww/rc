# Quick start

This page helps you create your first <RcWorkspace /> and run a command in it with
`rcctl`.

You mirror a <TechGit /> repository into the cluster, branch a <RcWorktree /> from it, mount
the Worktree in a persistent Workspace, and open a shell. It takes a few
minutes on a cluster that already runs rc.

## Prerequisites {#prerequisites}

The checks are read-only. They assume rc in the <KubernetesNamespace>namespace</KubernetesNamespace> `rc-system`, as in
[Installation](../deploy/installation.md).

<Prerequisites check="kubectl cluster-info
kubectl get crd workspaces.workspaces.rc.ayaka.io repositories.repositories.rc.ayaka.io worktrees.repositories.rc.ayaka.io
kubectl -n rc-system get deploy rc-controller-manager
kubectl get storageclass csi-hostpath-sc -o jsonpath='{.volumeBindingMode}'
kubectl get namespace development">
<Prerequisite title="A kubeconfig that can reach the cluster" command="kubectl cluster-info">

`rcctl` reads kubeconfig the same way as `kubectl`.

</Prerequisite>
<Prerequisite title="rc is installed" command="kubectl get crd workspaces.workspaces.rc.ayaka.io repositories.repositories.rc.ayaka.io worktrees.repositories.rc.ayaka.io
kubectl -n rc-system get deploy rc-controller-manager">

See [Installation](../deploy/installation.md). To try rc on your own machine, use
a disposable Kind cluster, as described in the Kind section of that page.

</Prerequisite>
<Prerequisite title="A StorageClass with CSI volume cloning and Immediate binding" command="kubectl get storageclass csi-hostpath-sc -o jsonpath='{.volumeBindingMode}'">

The command prints `Immediate`. The examples use `csi-hostpath-sc`, which the
Kind setup creates. Replace it with your own. Whether the <KubernetesCSI>CSI driver</KubernetesCSI> can clone
volumes is in its documentation.

</Prerequisite>
<Prerequisite title="A namespace for your Workspaces" command="kubectl get namespace development">

The examples use `development`.

</Prerequisite>
</Prerequisites>

## Install rcctl

Install `rcctl` with Homebrew on <TechMacOS /> or <TechLinux />:

```sh
brew install --cask nekomeowww/rc/rcctl
```

For release binaries or `go install`, see [Installation](../deploy/installation.md).

Every command accepts `--kubeconfig`, `--context`, and `--namespace` (`-n`).
The examples pass `-n development`.

## Mirror a repository

A <RcRepository /> is a mirror of a <TechGit /> remote, stored on a <KubernetesPVC /> in the cluster.
Create one:

```sh
rcctl -n development repo clone https://github.com/nekomeowww/rc.git \
  --name rc \
  --storage-class csi-hostpath-sc
```

The command waits until the mirror is ready. Public repositories need no
credential. For a private repository, import a <RcCredential>credential</RcCredential> first, as described
in [Import credentials](../cli/credentials.md).

## Branch a Worktree

A <RcWorktree /> is an independent checkout, made by cloning the <RcRepository />'s <KubernetesPVC />.
It has its own branch, files, and <TechGit /> history, so changes in one Worktree do
not affect another.

```sh
rcctl -n development worktree add --repo rc --name rc-dev --branch feat/demo
```

## Create a Workspace

A <RcWorkspace /> is a persistent development machine with its own home volume.
Create one, and mount the <RcWorktree /> at `/workspace/rc`:

```sh
rcctl -n development workspace create dev \
  --image ghcr.io/nekomeowww/rc/runner:<version> \
  --storage-class csi-hostpath-sc

rcctl -n development workspace mount worktree rc-dev --workspace dev --path rc
```

Replace `<version>` with the rc release that your <RcManager>controller</RcManager> runs. Without
`--image`, the controller's default <RcRunnerImage>runner image</RcRunnerImage> is used.

## Run a command

Open an interactive shell in the <RcWorktree />:

```sh
rcctl -n development exec -it --cwd /workspace/rc dev -- sh
```

Put `rcctl` flags before the <RcWorkspace /> name. Everything after `--` is the
command. The command runs under `rc-kube`, the supervisor in the <RcWorkspacePod />,
so it keeps running if your terminal disconnects.

## Day-2 commands

```sh
rcctl -n development ps                    # List running processes
rcctl -n development logs <process-id>     # Read a process transcript
rcctl -n development attach <process-id>   # Reconnect to a running terminal
rcctl -n development cp ./file dev:/workspace/rc/file   # Copy a file into the Workspace
rcctl -n development workspace stop dev    # Suspend compute, keep storage
rcctl -n development workspace start dev   # Start it again
rcctl -n development doctor                # Read-only health and storage audit
```

## Clean up

Delete the <RcWorkspace />, then the <RcWorktree /> and the <RcRepository />:

```sh
rcctl -n development workspace delete dev
rcctl -n development worktree delete rc-dev
rcctl -n development repo delete rc
```

A Worktree that you added with `worktree add` has its own lifetime, so
deleting the Workspace does not delete it.

## Next steps

- [Concepts](concepts.md): the resources you just used, and how they relate.
- [Command Line Interface](../cli/README.md): credentials, `repo sync`, temporary runs, lifetimes, and processes.
- [Environments](../environments/README.md): give every new <RcWorkspace /> the same tools.
- [Protocols & SDKs](../connect/README.md): use Workspaces over <TechSSH /> or from the <TechE2B /> or <TechOpenSandbox /> SDKs.
