# Quick start

Go from zero to a working <RcWorkspace /> in a few minutes with <Rcctl />:

1. *(Optional)* Spin up a disposable local Kind cluster and install `rc`.
2. Mirror a <TechGit /> repository once into the cluster.
3. Clone an isolated <RcWorktree /> from it in seconds.
4. Attach the Worktree to a persistent <RcWorkspace /> and open a shell.

## Set up a local Kind cluster (optional) {#setup-kind}

Already have a <Kubernetes /> cluster with `rc` installed? Skip to [Prerequisites](#prerequisites).

If you want to try `rc` on your laptop (<TechMacOS /> or <TechLinux />), you need <TechDocker />, [Kind](https://kind.sigs.k8s.io/), <KubernetesKubectl />, and <TechHelm />:

```sh
git clone https://github.com/nekomeowww/rc.git
cd rc

make setup-kind KIND_CLUSTER=rc-dev
kubectl config use-context kind-rc-dev
kubectl create namespace development --dry-run=client -o yaml | kubectl apply -f -
```

`make setup-kind` creates the Kind cluster and installs `csi-driver-host-path` with the `csi-hostpath-sc` <KubernetesStorageClass /> (Kind's default `standard` class does not support volume cloning).

Next, install `rc` with the Kind preset and wait for the controller to come up:

```sh
helm upgrade --install rc oci://ghcr.io/nekomeowww/rc/charts/rc \
  --namespace rc-system --create-namespace \
  -f charts/rc/examples/values-kind.yaml

kubectl rollout status deployment/rc-controller-manager -n rc-system
```

> [!NOTE]
> Kind stores volumes inside the local node container and uses file copies for cloning. Keep this cluster for disposable tryouts; for production clusters, see [Installation](../deploy/installation.md).

## Prerequisites {#prerequisites}

These read-only checks confirm your cluster is ready. They assume `rc` runs in the `rc-system` <KubernetesNamespace>namespace</KubernetesNamespace>, Workspaces live in `development`, and your <KubernetesStorageClass /> is `csi-hostpath-sc` (matching the Kind setup above).

<Prerequisites check="kubectl cluster-info
kubectl get crd workspaces.workspaces.rc.ayaka.io repositories.repositories.rc.ayaka.io worktrees.repositories.rc.ayaka.io
kubectl -n rc-system get deploy rc-controller-manager
kubectl get storageclass csi-hostpath-sc -o jsonpath='{.volumeBindingMode}'
kubectl get namespace development">
<Prerequisite title="Cluster access via kubeconfig" command="kubectl cluster-info">

`rcctl` uses the same kubeconfig resolution as <KubernetesKubectl />.

</Prerequisite>
<Prerequisite title="rc installed in the cluster" command="kubectl get crd workspaces.workspaces.rc.ayaka.io repositories.repositories.rc.ayaka.io worktrees.repositories.rc.ayaka.io
kubectl -n rc-system get deploy rc-controller-manager">

Follow [Set up a local Kind cluster](#setup-kind) above, or [Installation](../deploy/installation.md) for an existing cluster.

</Prerequisite>
<Prerequisite title="StorageClass with CSI volume cloning and Immediate binding" command="kubectl get storageclass csi-hostpath-sc -o jsonpath='{.volumeBindingMode}'">

Expect `Immediate`. Replace `csi-hostpath-sc` with a StorageClass whose <KubernetesCSI>CSI driver</KubernetesCSI> supports <KubernetesCSIVolumeClone>volume cloning</KubernetesCSIVolumeClone> on non-Kind clusters.

</Prerequisite>
<Prerequisite title="Target namespace for Workspaces" command="kubectl get namespace development">

Create `development`, or substitute your own namespace with `-n`.

</Prerequisite>
</Prerequisites>

## Install rcctl {#install-rcctl}

Install via Homebrew on <TechMacOS /> or <TechLinux /> (release binaries and `go install` are in [Installation](../deploy/installation.md)):

```sh
brew install --cask nekomeowww/rc/rcctl
```

Every `rcctl` command accepts `--kubeconfig`, `--context`, and `--namespace` (`-n`); the commands below use `-n development`.

## 1. Mirror a repository {#mirror-a-repository}

A <RcRepository /> keeps a persistent Git mirror on a cluster PVC so Worktrees can clone locally:

```sh
rcctl -n development repo clone https://github.com/nekomeowww/rc.git \
  --name rc \
  --storage-class csi-hostpath-sc
```

- Blocks until the initial mirror is ready.
- Public repos need no credentials; for private remotes, import a <RcCredential /> first ([Import credentials](../cli/credentials.md)).

## 2. Branch a Worktree {#branch-a-worktree}

Clone an isolated <RcWorktree /> (own branch, files, and Git history) from the Repository mirror in seconds via a <KubernetesCSIVolumeClone />:

```sh
rcctl -n development worktree add --repo rc --name rc-dev --branch feat/demo
```

## 3. Create a Workspace and mount the Worktree {#create-a-workspace}

A <RcWorkspace /> is a persistent development machine with its own home volume. Create one and attach the Worktree:

```sh
rcctl -n development workspace create dev \
  --image ghcr.io/nekomeowww/rc/runner:<version> \
  --storage-class csi-hostpath-sc

rcctl -n development workspace mount worktree rc-dev --workspace dev --path rc
```

- Replace `<version>` with the release running on your <RcManager>controller</RcManager>, or omit `--image` for the default <RcRunnerImage>runner image</RcRunnerImage>.
- Mounted Worktrees appear under `/workspace/<path>`.

## 4. Open a shell {#run-a-command}

Start an interactive shell inside the mounted Worktree:

```sh
rcctl -n development exec -it --cwd /workspace/rc dev -- sh
```

- `rcctl` flags go before the Workspace name; everything after `--` runs in the Workspace.
- Inside the <RcWorkspacePod />, <RcKube /> supervises the process so closing your terminal leaves it running.

## Common day-2 commands {#day-2-commands}

```sh
rcctl -n development ps                    # List running processes
rcctl -n development logs <process-id>     # Read a process transcript
rcctl -n development attach <process-id>   # Reconnect to a running terminal
rcctl -n development cp ./file dev:/workspace/rc/file   # Copy a file into the Workspace
rcctl -n development workspace stop dev    # Suspend compute, keep storage
rcctl -n development workspace start dev   # Start it again
rcctl -n development doctor                # Read-only health and storage audit
```

## Clean up {#clean-up}

Remove the resources created in this walkthrough:

```sh
rcctl -n development workspace delete dev
rcctl -n development worktree delete rc-dev
rcctl -n development repo delete rc
```

Worktrees created with `worktree add` have independent lifetimes, so deleting the Workspace leaves them intact.

If you created the disposable Kind cluster above, delete it when you are done:

```sh
make cleanup-kind KIND_CLUSTER=rc-dev
```

## Next steps {#next-steps}

- [Concepts](concepts.md): how Repositories, Worktrees, and Workspaces fit together.
- [Command Line Interface](../cli/README.md): credentials, `repo sync`, ephemeral runs, lifecycles, and process management.
- [Environments](../environments/README.md): share pre-installed toolchains across Workspaces with <RcWorkspaceEnvironment>WorkspaceEnvironments</RcWorkspaceEnvironment>.
- [Protocols & SDKs](../connect/README.md): connect over <TechSSH /> or via the <TechE2B /> and <TechOpenSandbox /> SDKs.
