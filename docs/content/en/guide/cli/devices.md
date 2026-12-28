# `rcctl devices` {#rcctl-devices}

Create and control simulators, emulators, and other <RcDevice>Devices</RcDevice> provisioned from your cluster's <RcDeviceDefinition>DeviceDefinitions</RcDeviceDefinition> using `rcctl devices` (alias `device`).

> [!NOTE]
> Devices are an experimental API. See [Devices & Runtimes](../deploy/targets/devices.md) for platform support and setup.

```sh
rcctl devices list-possible                                   # DeviceDefinitions of the cluster
rcctl devices create ios-dev -d iphone-duo-ios-27-2 --workspace ws-dev
rcctl devices port-forward ios-dev stream
```

Additional subcommands let you start, stop, pause, attach, or detach a Device, install apps onto it, and trigger hardware actions (`rotate`, `fold`, `button`).

## Next steps {#next-steps}

- [`rcctl devices` reference](../../reference/cli/rcctl.md#rcctl-devices): every subcommand and flag.
- [Devices & Runtimes](../deploy/targets/devices.md): how <RcDevice>Devices</RcDevice> work.
