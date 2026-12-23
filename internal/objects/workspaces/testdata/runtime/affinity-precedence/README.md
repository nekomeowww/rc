# affinity-precedence

NOTICE: pins current behavior; ADR 0016 changes it.

The Workspace and a matching RuntimeDefinition both set `affinity`. Today
the Workspace affinity wins and the RuntimeDefinition affinity is dropped, the
opposite of the `nodeSelector` precedence in `nodeselector-conflict`.
