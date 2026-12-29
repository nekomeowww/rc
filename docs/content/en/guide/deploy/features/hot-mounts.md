# Worktree hot mounts (rc-node)

A Linux <RcWorkspace /> can mount a <RcWorktree /> while its processes keep running. `rc-node`, a node plugin that ships in the rc-kube image, attaches each hot mount to the running <RcWorkspacePod>Workspace Pod</RcWorkspacePod>. It does not restart the Pod. The design is [ADR 0018](../../../../../adr/0018-hot-mount-worktrees-through-a-node-plugin.md).

The <TechHelm /> chart installs these parts in the release namespace when `rcNode.enabled` is `true` (the default):

| Object | Purpose |
| --- | --- |
| DaemonSet `<release>-rc-node` | Runs `rc-node` and the `node-driver-registrar` sidecar on every Linux node |
| CSIDriver `hotmounts.workspaces.rc.ayaka.io` | Lets Workspace Pods use the hot-mount bus as inline (`Ephemeral`) CSI volumes |
| ServiceAccount, ClusterRole, ClusterRoleBinding | Lets `rc-node` read Pods, PVCs, and PVs, patch `pods/status`, and write Events |

The Kustomize manifests in `config/rc-node/` install the same objects.

## Requirements {#requirements}

- **A privileged system namespace.** `rc-node` runs privileged with `hostPID` and mounts the kubelet directory with `Bidirectional` propagation. The release namespace must allow the `privileged` Pod Security level. Workspace namespaces do not need it: the Workspace Pod and the carrier Pod pass `restricted`.
- **Linux 5.12 or later on the nodes.** `rc-node` uses `openat2`, `open_tree`, `move_mount`, and `mount_setattr`. Workspaces with `hostUsers: false` (Sysbox, or `runc` with user namespaces) also need a Worktree file system that supports idmapped mounts.
- **Inline CSI volumes must be allowed.** An admission policy that rejects inline CSI volumes, or allows only a list of drivers, must allow `hotmounts.workspaces.rc.ayaka.io`.
- **Kata needs virtiofsd `--announce-submounts`.** Without it, the Kata guest does not see mounts that `rc-node` adds below the shared directory.
- **The kubelet directory and the CRI socket.** The defaults are `/var/lib/kubelet` and `unix:///run/containerd/containerd.sock`. Set `rcNode.kubeletDir` and `rcNode.criEndpoint` for distributions that move them.

## Turn hot mounts off {#turn-off}

Set `rcNode.enabled: false` to install rc without the DaemonSet, the CSIDriver, and their RBAC. See the [`rcNode` values](../../../reference/helm-values.md#values-rcnode) for the image, tolerations, priority class, and resources.
