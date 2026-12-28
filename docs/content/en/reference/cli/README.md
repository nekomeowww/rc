# Command Line

rc ships three binaries. Each reference page is generated from the binary's command tree and documents every command, alias, example, and flag.

| Binary | Invoked by | Runs on | Reference |
| --- | --- | --- | --- |
| <Rcctl /> (`rcctl`) | Users, agents, operators | Local host or CI with a kubeconfig | [rcctl](rcctl.md) |
| <RcManager>rc-manager</RcManager> | <TechHelm>Helm chart</TechHelm>, as `/manager` in the controller image | `rc-controller-manager` <KubernetesDeployment /> and optional <RcSandboxGateway /> Deployment (`/manager data-plane-gateway`) | [rc-manager](rc-manager.md) |
| <RcKube /> (`rc-kube`) | rc runtime | Entry point of every <RcWorkspacePod />; invoked via Pod exec by the manager and `rcctl` | [rc-kube](rc-kube.md) |

- **Daily usage:** Most users only run `rcctl`.
- **Operator settings:** Configure `rc-manager` via [rc-manager-config](../../configuration/manager-config.md) or Helm `extraArgs`.
- **In-Pod internals:** `rc-kube` is documented for inspection and troubleshooting rather than direct invocation.
- **Installed help:** Every command supports `-h` / `--help` matching the installed binary version.

## See also {#see-also}

- [Helm Values](../helm-values.md)
- [Custom Resources](../crds/README.md)
