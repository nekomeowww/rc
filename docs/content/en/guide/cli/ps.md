# `rcctl ps` {#rcctl-ps}

List, inspect, reattach to, and stop supervised processes started by `rcctl run` or `rcctl exec`, and copy files to or from a running <RcWorkspace />.

## Process commands {#manage-processes}

Each command started by `run` or `exec` creates a <RcWorkspaceExec /> object that expires 10 minutes after exit. Inside the <RcWorkspace />, the <RcKube>rc-kube</RcKube> supervisor keeps transcripts and process history much longer—90 days and 15,000 entries by default, controlled by `spec.executionRetention`.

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

Transfer files and directories between your machine and a running <RcWorkspace /> with `rcctl cp` ([reference](../../reference/cli/rcctl.md#rcctl-cp)):

```sh
rcctl -n development cp ./local.txt dev:/workspace/rc/local.txt
rcctl -n development cp dev:/workspace/rc/artifacts ./artifacts
```

- Write the remote side as `WORKSPACE:PATH`; relative paths resolve from the Workspace directory.
- Transfers stream directly through `rc-kube`, with no size cap and full binary support.

## Next steps {#next-steps}

- [`rcctl ps`](../../reference/cli/rcctl.md#rcctl-ps), [`rcctl logs`](../../reference/cli/rcctl.md#rcctl-logs), [`rcctl attach`](../../reference/cli/rcctl.md#rcctl-attach), [`rcctl stop`](../../reference/cli/rcctl.md#rcctl-stop), [`rcctl inspect`](../../reference/cli/rcctl.md#rcctl-inspect), [`rcctl rm`](../../reference/cli/rcctl.md#rcctl-rm), and [`rcctl cp`](../../reference/cli/rcctl.md#rcctl-cp) reference: every flag.
- [Concepts: Processes](../get-started/concepts.md#processes): how `rc-kube` supervises processes.
