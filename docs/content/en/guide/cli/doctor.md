# `rcctl doctor` {#rcctl-doctor}

`rcctl doctor` is a read-only audit of storage, runtime failures, references,
deletion blockers, and <RcRuntimeDefinition>RuntimeDefinitions</RcRuntimeDefinition> (ties, conflicts, stacking). Run it
before an upgrade, or when a <RcWorkspace /> does not become ready
([reference](../../reference/cli/rcctl.md#rcctl-doctor)):

```sh
rcctl -n development doctor
rcctl doctor -A -o wide
```

## Next steps {#next-steps}

- [`rcctl doctor` reference](../../reference/cli/rcctl.md#rcctl-doctor): every subcommand and flag.
- [Doctor](../operate/doctor.md): what each check reports and how to fix it.
