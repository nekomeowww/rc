# Workspace references

These documents cover the Workspace lifecycle, storage, Environments, Setups and OS runtimes.
Start with [ADR 0015](../../../adr/0015-controller-responsibilities.md) for the accepted controller boundaries.

| Date | Document | Type | Summary |
| --- | --- | --- | --- |
| 2026-12-19 | [Workspace reconciliation](2026-12-19-workspace-reconcile-spec.md) | `spec` | Responsibilities in the main reconciliation path, explicit resource operations, status publication and isolated Kind acceptance. |
| 2026-12-18 | [Workspace controller refactor](2026-12-18-workspaces-controller-refactor-spec.md) | `spec` | Original proposal for layered domain models, optional features and a `reconcilex` pipeline, with 30 user stories and test boundaries. |
| 2026-12-18 | [Controller architecture and migration](2026-12-18-workspaces-controller-refactor-design.md) | `design` | Comparison with other operators, 11 verified defects, code quality measurements, proposed packages and call graphs, and delivery slices 0–6. |
| 2026-12-18 | [Go ecosystem review](2026-12-18-workspaces-ecosystem-scouting-review.md) | `review` | Go 1.27 library choices to adopt, defer or avoid, changes by module, and removal of `mergo` and `conc` from `go.mod`. |
| 2026-12-18 | [Go APIs and reconciliation primitives](2026-12-18-workspaces-api-and-reconcilex-primitives-design.md) | `design` | Proposed Go exports, single-error control flow and shared primitives in `pkg/k8s/reconcilex`, `volumeclaim` and `conditions`. |
