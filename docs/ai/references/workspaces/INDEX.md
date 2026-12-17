# Workspaces References

Workspace lifecycle, storage, environments, setups, and OS runtime notes.

| Date | Document | Type | Summary |
| --- | --- | --- | --- |
| 2026-12-18 | [`2026-12-18-workspaces-controller-refactor-spec.md`](2026-12-18-workspaces-controller-refactor-spec.md) | `spec` | Formal refactoring specification for workspace controllers: layered models, pluggable features, `reconcilex` pipelines, 30 user stories, and testing seams. |
| 2026-12-18 | [`2026-12-18-workspaces-controller-refactor-design.md`](2026-12-18-workspaces-controller-refactor-design.md) | `design` | Architecture audit and target design: peer operator benchmarks, 11 verified structural-collapse bugs, quantitative smell inventory, post-refactor package tree, end-to-end call graphs, and Slice 0–6 roadmap. |
| 2026-12-18 | [`2026-12-18-workspaces-ecosystem-scouting-review.md`](2026-12-18-workspaces-ecosystem-scouting-review.md) | `review` | Go 1.27 stdlib and ecosystem scouting verdict matrix (Adopt Now / Defer / Trap-Avoid), exact module-level transformation map, and `go.mod` dependency cleanup (`mergo`, `conc`). |
| 2026-12-18 | [`2026-12-18-workspaces-api-and-reconcilex-primitives-design.md`](2026-12-18-workspaces-api-and-reconcilex-primitives-design.md) | `design` | Exact Go exported API surface, single-error `reconcilex` control flow, and cross-controller `pkg/k8s/reconcilex` / `volumeclaim` / `conditions` operator framework primitives. |
