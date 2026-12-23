# nodeselector-conflict

NOTICE: pins current behavior; ADR 0016 changes it.

The Workspace and a matching RuntimeDefinition set the same
`nodeSelector` key. Today the RuntimeDefinition value overwrites the
Workspace value, and other Workspace keys are kept.
