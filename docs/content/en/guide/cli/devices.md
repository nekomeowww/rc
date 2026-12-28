# `rcctl devices` {#rcctl-devices}

`rcctl devices` (alias `device`) manages <RcDevice>Devices</RcDevice>: simulators, emulators, and
other device instances created from a cluster's <RcDeviceDefinition>DeviceDefinitions</RcDeviceDefinition>. Devices are
an experimental API; see [Devices & Runtimes](../deploy/targets/devices.md)
([reference](../../reference/cli/rcctl.md#rcctl-devices)).

```sh
rcctl devices list-possible                                   # DeviceDefinitions of the cluster
rcctl devices create ios-dev -d iphone-duo-ios-27-2 --workspace ws-dev
rcctl devices port-forward ios-dev stream
```

Other subcommands start, stop, pause, attach, and detach a Device, install an
app on it, and drive its hardware (`rotate`, `fold`, `button`).

## Next steps {#next-steps}

- [`rcctl devices` reference](../../reference/cli/rcctl.md#rcctl-devices): every subcommand and flag.
- [Devices & Runtimes](../deploy/targets/devices.md): how <RcDevice>Devices</RcDevice> work.
