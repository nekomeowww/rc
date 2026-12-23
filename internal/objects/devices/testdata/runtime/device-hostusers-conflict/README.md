# device-hostusers-conflict

The Device sets `spec.pod.hostUsers: true` on the sysbox runtime, whose
built-in preset sets `hostUsers: false`. ADR 0016 gives `hostUsers` to
whichever side sets it, and different values on both sides are a conflict:
resolution fails with reason `RuntimeSchedulingConflict` at
`spec.pod.hostUsers`. Before ADR 0016 the Device value overrode the preset.
