# device-placement-join

A Device resolves its runtime through the same resolver as Workspaces, with
fewer Features (none). The applied RuntimeDefinition `sysbox-pool` and the
Device's own `spec.pod.nodeSelector` join, `hostUsers: false` comes from the
sysbox preset, and the unaccepted `broken-when` definition is listed as
skipped.
