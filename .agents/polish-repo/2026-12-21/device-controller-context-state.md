# DeviceReconciler Context State Smuggling & Duplicated Condition Trios

- **Date:** 2026-12-21
- **Commit / Permalink:** `58fe5ba6`
- **Files / Lines:** `internal/controllers/devices/device_controller.go#L78-L97`, `internal/controllers/devices/device_controller.go#L404-L631`
- **Friction Type:** `api-smell`

## Observation
`DeviceReconciler` passes a mutable `*deviceReconcileState` through `context.Context` (`deviceStateContextKey`), hiding step data dependencies (`state.pod`, `state.accessToken`, `state.internalToken` are read in `device_controller.go` but written in sibling files) and silently returning a fresh empty struct on missing key. The same 3-call `conditions.Set` trio (`RuntimeReady`, `EndpointsReady`, `Ready`) is repeated 6 times, and `checkIdleTimeout` mutates `dev.Spec.DesiredState` in place without an explicit persist comment.

## Trigger Condition
Next `polish-repo` pass on `internal/controllers/devices` or when `alint` flags `design/idiomatic-go-taste` context smuggling.

## Candidate `alint` Rule / Refactor
Replace `deviceStateContextKey` with an explicit typed reconcile context struct (matching `workspaceContext` / `environmentContext`), extract a single condition-bundle helper, and separate idle detection from spec mutation.
