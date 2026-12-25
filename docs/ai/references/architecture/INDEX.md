# Architecture References

Cross-cutting design decisions, system boundaries, and repository-wide reviews.

| Date | Document | Type | Summary |
| --- | --- | --- | --- |
| 2026-12-24 | [Reconcile and runtime redesign](2026-12-24-reconcile-and-runtime-redesign-spec.md) | spec | Implemented. One controller per kind with condition-owned phases, one Runtime Definition per workload, and the delivery order of the refactor; durable rules moved to [ADR 0017](../../../adr/0017-reconcile-with-watches-cache-and-one-status-write.md), the [reconcilex README](../../../../pkg/k8s/reconcilex/README.md), and "Reconcile Rules" in `AGENTS.md` |
| 2026-12-25 | [Follow-up slices](2026-12-25-follow-up-slices-note.md) | note | Open work after the redesign and Pod Modules: slices in progress, proposed slices that need approval, known bugs, and debt, each with evidence and what unblocks it |
