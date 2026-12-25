# no-fallback-deleted

The Workspace has a Pod and recorded `retired-pool` as its applied
RuntimeDefinition, but `retired-pool` was deleted. Another definition,
`other-pool`, would select the Workspace. ADR 0016 never falls back to another
candidate: resolution fails with reason
`AppliedRuntimeDefinitionUnavailable`. The resolver's action for a Workspace
with a Pod is `Hold`, which keeps the Pod and its recorded runtime.
