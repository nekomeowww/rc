# 命令行

rc 包含三个二进制程序。各参考页均由对应命令树自动生成，覆盖全部子命令、别名、示例与参数。

| 二进制 | 调用方 | 运行位置 | 参考 |
| --- | --- | --- | --- |
| <Rcctl />（`rcctl`） | 用户、Agent、运维人员 | 配置了 kubeconfig 的本地主机或 CI 环境 | [rcctl](rcctl.md) |
| <RcManager>rc-manager</RcManager> | <TechHelm>Helm chart</TechHelm>，以控制器镜像内 `/manager` 运行 | `rc-controller-manager` <KubernetesDeployment /> 及可选 <RcSandboxGateway /> Deployment（`/manager data-plane-gateway`） | [rc-manager](rc-manager.md) |
| <RcKube />（`rc-kube`） | rc 运行时 | 各 <RcWorkspacePod /> 入口进程；manager 与 `rcctl` 通过 Pod exec 调用其子命令 | [rc-kube](rc-kube.md) |

- **日常使用：** 绝大多数场景只需使用 `rcctl`。
- **集群运维：** `rc-manager` 优先通过 [rc-manager-config](../../configuration/manager-config.md) 配置，需要参数级覆盖时使用 Helm `extraArgs`。
- **Pod 内部命令：** 列出 `rc-kube` 便于排查和理解 Pod 运行时行为，通常无需直接调用。
- **内置帮助：** 所有命令均支持 `-h` / `--help`，输出与当前安装版本完全一致的帮助信息。

## 另请参阅 {#see-also}

- [Helm Values](../helm-values.md)
- [自定义资源](../crds/README.md)
