# `rcctl doctor` {#rcctl-doctor}

Run a read-only health audit across a <KubernetesNamespace>namespace</KubernetesNamespace> or the entire cluster before upgrading `rc`, or whenever a <RcWorkspace /> gets stuck before becoming ready.

`rcctl doctor` checks storage state, runtime failures, dangling references, deletion blockers, and <RcRuntimeDefinition>RuntimeDefinitions</RcRuntimeDefinition> (ties, conflicts, and stacking):

```sh
rcctl -n development doctor
rcctl doctor -A -o wide
```

## Next steps {#next-steps}

- [`rcctl doctor` reference](../../reference/cli/rcctl.md#rcctl-doctor): every subcommand and flag.
- [Doctor](../operate/doctor.md): what each check reports and how to resolve findings.
