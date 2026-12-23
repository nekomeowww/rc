# pin-changing-winner

The Workspace has a Pod and recorded `old-pool`, which pins. A new
definition, `new-pool`, now wins at a higher priority and uses the default
`ReplaceWhenIdle`. ADR 0016 uses `Pin` when either the old or the new
definition pins, so the action is `Pin`: the Workspace is Outdated and keeps
its Pod.
