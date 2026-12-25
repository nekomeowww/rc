# nodeselector-conflict

The Workspace and a matching RuntimeDefinition set the same `nodeSelector`
key to different values. ADR 0016 joins `nodeSelector` keys and reports the
same key with different values as a conflict: resolution fails with reason
`RuntimeSchedulingConflict` at `spec.nodeSelector[pool.example.com/name]`, and
the message shows both values. No Pod is rendered.

Before ADR 0016 the RuntimeDefinition value overwrote the Workspace value.
