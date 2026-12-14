# Kata RuntimeClass Prefix Coupling for Pod Rebuild on Resize

- **Date:** 2026-12-14
- **Commit / Permalink:** `fix/kata-resource-resize-replace-pod` (PR #408)
- **Files / Lines:** `internal/runtime/platform/pods.go#L1060-L1071`
- **Friction Type:** `api-smell`

## Observation
`RuntimeClassRequiresPodRebuildForResize` currently identifies microVM runtimes by checking a `"kata"` prefix on `pod.Spec.RuntimeClassName`. Any future microVM RuntimeClass that does not start with `"kata"` (for example, a custom Firecracker or Cloud Hypervisor RuntimeClass name) would silently fall back to `pods/resize` in-place patching instead of rebuilding the Pod.

## Trigger Condition
When a non-`kata`-prefixed microVM RuntimeClass is added to `rc-manager-config`, or when an operator needs to opt a Kata RuntimeClass back into in-place memory hotplug (`static_sandbox_resource_mgmt = false`).

## Candidate `alint` Rule / Refactor
Promote the RuntimeClass resize strategy into `ManagerConfig` (for example, `runtime.rebuildOnResizeRuntimeClasses` matching the existing `matchRuntimeClasses` pattern in `internal/managerconfig/rollout.go`) with `"kata*"` as the default fallback.
