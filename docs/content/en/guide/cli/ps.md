# `rcctl ps` {#rcctl-ps}

Every command that `rcctl run` or `rcctl exec` starts is a supervised process.
These commands list, inspect, attach to, and stop those processes, and copy
files to and from a running <RcWorkspace />.

## Process commands {#manage-processes}

Each command started by `run` or `exec` creates a <RcWorkspaceExec />, which expires
10 minutes after the command finishes. The <RcWorkspace />'s `rc-kube` supervisor
keeps the process history longer: 90 days and 15,000 entries by default, set by
`spec.executionRetention`.

```sh
rcctl -n development ps                    # running processes in this namespace
rcctl -n development ps -a                 # include finished processes
rcctl -n development ps --workspace dev    # one Workspace

# Replace PROCESS_ID with an ID from rcctl ps:
rcctl -n development inspect PROCESS_ID
rcctl -n development logs PROCESS_ID
rcctl -n development attach PROCESS_ID
rcctl -n development stop PROCESS_ID
rcctl -n development rm PROCESS_ID         # delete a finished execution and its transcript
```

## Copy files {#copy-files}

`rcctl cp` copies files and directories to and from a running <RcWorkspace />. Write
the Workspace side as `WORKSPACE:PATH`. A relative path starts at the
Workspace directory. The copy streams through `rc-kube`, so size and binary
content are not limited ([reference](../../reference/cli/rcctl.md#rcctl-cp)).

```sh
rcctl -n development cp ./local.txt dev:/workspace/rc/local.txt
rcctl -n development cp dev:/workspace/rc/artifacts ./artifacts
```

## Next steps {#next-steps}

- [`rcctl ps`](../../reference/cli/rcctl.md#rcctl-ps), [`rcctl logs`](../../reference/cli/rcctl.md#rcctl-logs), [`rcctl attach`](../../reference/cli/rcctl.md#rcctl-attach), [`rcctl stop`](../../reference/cli/rcctl.md#rcctl-stop), [`rcctl inspect`](../../reference/cli/rcctl.md#rcctl-inspect), [`rcctl rm`](../../reference/cli/rcctl.md#rcctl-rm), and [`rcctl cp`](../../reference/cli/rcctl.md#rcctl-cp) reference: every flag.
- [Concepts: Processes](../get-started/concepts.md#processes): how `rc-kube` supervises processes.
