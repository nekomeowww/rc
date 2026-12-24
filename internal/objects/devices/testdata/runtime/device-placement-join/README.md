# device-placement-join

A Device resolves its runtime through the same resolver as Workspaces. It
asks for no GPU, so it requests no Features (see `device-gpu-feature`). The
applied RuntimeDefinition `sysbox-pool` and the Device's own
`spec.pod.nodeSelector` join, `hostUsers: false` comes from the sysbox
preset, and the unaccepted `broken-when` definition is listed as skipped.
