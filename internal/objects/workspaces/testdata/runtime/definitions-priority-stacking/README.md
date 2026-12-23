# definitions-priority-stacking

NOTICE: pins current behavior; ADR 0016 changes it.

Two RuntimeDefinitions match with priorities 10 and 20. Today they stack in
ascending priority order, and each later `pod.nodeSelector` and
`pod.tolerations` replaces the earlier value as a whole: the key
`pool.example.com/low-only` and the `pool.example.com/low` toleration from the
lower-priority definition are dropped. Capability fields still merge field by
field, so `storage.lxcfs.supported: false` from the lower-priority definition
survives.
