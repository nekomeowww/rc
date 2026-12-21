# Device Reconciler Convergence & Pod Invocation Contract Debt

- **Date:** 2026-12-22
- **Commit / Permalink:** PR #585 (`feat/device-x86sim-runtime`)
- **Files / Lines:** `internal/controllers/devices/device_controller.go#L82-L165`, `internal/objects/devices/podspec.go#L77-L89`, `pkg/k8s/devicedef/driver.go#L198-L310`, `internal/datad/sandbox/device/driver.go#L41-L52`
- **Friction Type:** `api-smell`, `jump-around`, `repeated-pattern`

## Observation
During the PR #585 `alint` + cold-read audit, several pre-existing issues outside PR #585's diff surfaced repeatedly:
1. `DeviceReconciler` (`device_controller.go`) still shuttles mutable `deviceReconcileState` through `context.WithValue`, uses `handler.EnqueueRequestsFromMapFunc` in `runtimeDefinitionWatch` instead of `reconcilex.NewWatchHandler` (missing old-selector fan-out when narrowing `RuntimeDefinition.spec.match`), and spreads guest lifecycle + status transitions across free functions.
2. `deviceobj.BuildPod` takes 9 positional arguments (5 `string`s + 2 maps + 1 `bool`), and the `rc-kube serve-device` CLI/env contract is still declared in both `internal/objects/devices/podspec.go` and `cmd/rc-kube/serve_device.go`.
3. `devicedef.DriverConfig` centralizes per-branch `Validate`/`ApplyOverride` switches instead of delegating to methods on each branch struct (unlike `pkg/k8s/runtimedef`), and `ApplyOverride` returns a multi-field value struct alongside an error.
4. `sandboxdevice.Driver.HardwareInfo` is noun-named despite taking a `context.Context` and returning an error.

## Trigger Condition
Next `house-keeping` pass or before adding a second Device driver backend (`android`, `qemu`, or `peachSim`).

## Candidate `alint` Rule / Refactor
Already covered by existing `.alint/k8s/convergent-reconcile`, `.alint/design/responsibility-boundaries`, `.alint/design/api-shape`, and `.alint/design/idiomatic-go-taste` rules. Refactor in a dedicated follow-up PR:
- Switch `runtimeDefinitionWatch` to `reconcilex.NewWatchHandler` and replace `deviceReconcileState` context smuggling with an explicit reconciler run struct.
- Replace `BuildPod`'s 9 positional args with `PodBuildInput` and introduce a shared `serve-device` command builder under `internal/runtime/rckube`.
- Delegate `devicedef.DriverConfig` branch validation/overrides to branch methods and rename `Driver.HardwareInfo` to `GetHardwareInfo`.
- Extract a tiny shared argv/shell-escape `Command` helper across `pkg/needy` and `pkg/x86sim` when a third CLI wrapper package is added, and cache resolved binary paths inside `x86sim.Client`.
