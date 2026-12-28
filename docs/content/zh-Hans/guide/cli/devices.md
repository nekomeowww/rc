# `rcctl devices` {#rcctl-devices}

使用 `rcctl devices`（别名 `device`）从集群的 <RcDeviceDefinition /> 创建并控制模拟器、仿真器及其他 <RcDevice /> 实例。

> [!NOTE]
> Device 仍为实验性 API，平台支持与部署要求见[设备与运行时](../deploy/targets/devices.md)。

```sh
rcctl devices list-possible                                   # 集群的 DeviceDefinition
rcctl devices create ios-dev -d iphone-duo-ios-27-2 --workspace ws-dev
rcctl devices port-forward ios-dev stream
```

其他子命令还支持启动、停止或暂停 Device，将其挂接到 Workspace 或解除挂接，在设备上安装应用，以及触发硬件操作（`rotate`、`fold`、`button`）。

## 下一步 {#next-steps}

- [`rcctl devices` 参考](../../reference/cli/rcctl.md#rcctl-devices)：所有子命令和参数。
- [设备与运行时](../deploy/targets/devices.md)：了解 <RcDevice /> 的工作方式。
