# 命令行

rc 提供三个可执行文件。下面每个页面都由对应可执行文件的命令树生成，列出每个命令及其用法、别名、示例和参数。

| 可执行文件 | 由谁运行 | 在哪里运行 | 参考 |
| --- | --- | --- | --- |
| `rcctl` | 你，或代表你操作的 Agent | 你的机器或 CI，使用 kubeconfig | [rcctl](rcctl.md) |
| `rc-manager` | Helm chart，以控制器镜像中的 `/manager` 运行 | `rc-controller-manager` Deployment，以及可选的 Data Plane Gateway Deployment（`/manager data-plane-gateway`） | [rc-manager](rc-manager.md) |
| `rc-kube` | rc 自身 | 每个 Workspace 运行时 Pod，作为 Pod 的入口程序；manager 和 `rcctl` 通过 Pod exec 运行它的子命令 | [rc-kube](rc-kube.md) |

大多数用户只需要 `rcctl`。运维人员通过 Helm chart（`extraArgs`）设置 `rc-manager` 的参数，大多数设置也可以通过 [manager 配置](../../configuration/manager-config.md) 设置。列出 `rc-kube` 是为了让你了解 rc 在 Pod 中运行了什么，你不需要直接调用它。

每个命令都接受 `-h` 或 `--help`，它会为你安装的版本打印与这些页面相同的信息。

## 另请参阅 {#see-also}

- [Helm Values](../helm-values.md)
- [自定义资源](../crds/README.md)
