# affinity-precedence

The Workspace and a matching RuntimeDefinition both set `affinity`. ADR 0016
gives `affinity` to whichever side sets it, and setting it on both sides is a
conflict: resolution fails with reason `RuntimeSchedulingConflict` at
`spec.affinity`, and the message shows the value from each side. No Pod is
rendered.

Before ADR 0016 the Workspace affinity won and the RuntimeDefinition affinity
was dropped.
