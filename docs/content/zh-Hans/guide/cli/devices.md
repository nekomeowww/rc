# `rcctl devices` {#rcctl-devices}

`rcctl devices`（别名 `device`）管理 <RcDevice />：从集群的 <RcDeviceDefinition /> 创建的模拟器、仿真器和其他设备实例。Device 是实验性 API；见 [设备与运行时](../deploy/targets/devices.md)（[参考](../../reference/cli/rcctl.md#rcctl-devices)）。

```sh
rcctl devices list-possible                                   # 集群的 DeviceDefinition
rcctl devices create ios-dev -d iphone-duo-ios-27-2 --workspace ws-dev
rcctl devices port-forward ios-dev stream
```

其他子命令可以启动、停止、暂停 Device，把它挂接到 Workspace 或解除挂接，在上面安装应用，以及操作它的硬件（`rotate`、`fold`、`button`）。

## 下一步 {#next-steps}

- [`rcctl devices` 参考](../../reference/cli/rcctl.md#rcctl-devices)：所有子命令和参数。
- [设备与运行时](../deploy/targets/devices.md)：<RcDevice /> 的工作方式。
