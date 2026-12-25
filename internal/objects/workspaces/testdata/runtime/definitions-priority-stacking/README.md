# definitions-priority-stacking

Two RuntimeDefinitions select the Workspace with priorities 10 and 20. ADR
0016 applies only the highest-priority definition, `aa-high-priority`. Fields
it leaves empty come only from the built-in preset, so
`storage.lxcfs.supported: false` from the lower-priority definition no longer
leaks in: the default preset's LXCFS support applies and the Pod mounts LXCFS.
The `pool.example.com/low-only` key and the `pool.example.com/low`
toleration are absent because the lower-priority definition does not apply.

Before ADR 0016 the definitions stacked: Pod fields of the later definition
replaced the earlier ones as a whole, while capability fields merged field by
field.
