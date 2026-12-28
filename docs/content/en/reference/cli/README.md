# Command Line

rc ships three binaries. Each page below is generated from the binary's command tree and lists every command, its usage, aliases, examples, and flags.

| Binary | Who runs it | Where it runs | Reference |
| --- | --- | --- | --- |
| `rcctl` | You, or an agent acting for you | Your machine or CI, with a kubeconfig | [rcctl](rcctl.md) |
| `rc-manager` | The Helm chart, as `/manager` in the controller image | The `rc-controller-manager` Deployment, and the optional Data Plane Gateway Deployment (`/manager data-plane-gateway`) | [rc-manager](rc-manager.md) |
| `rc-kube` | rc itself | Every Workspace runtime Pod, as the Pod's entry point; the manager and `rcctl` run its subcommands through Pod exec | [rc-kube](rc-kube.md) |

Most users only need `rcctl`. Operators set `rc-manager` flags through the Helm chart (`extraArgs`) or, for most settings, through the [manager configuration](../../configuration/manager-config.md). `rc-kube` is documented so that you can read what rc runs in a Pod; you do not call it directly.

Every command accepts `-h` or `--help`, which prints the same information as these pages for the binary you have installed.

## See also

- [Helm Values](../helm-values.md)
- [Custom Resources](../crds/README.md)
