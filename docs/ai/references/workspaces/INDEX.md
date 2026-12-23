# Workspaces 参考文档索引

Workspace 生命周期、存储、Environment、Setup 与 OS 运行时相关参考文档。

| 日期 | 文档 | 类型 | 摘要 |
| --- | --- | --- | --- |
| 2026-12-18 | [`2026-12-18-workspaces-controller-refactor-spec.md`](2026-12-18-workspaces-controller-refactor-spec.md) | `spec` | Workspace 控制器重构正式规范：分层领域模型、可插拔特性、`reconcilex` 管道、30 条用户故事与测试接缝。 |
| 2026-12-18 | [`2026-12-18-workspaces-controller-refactor-design.md`](2026-12-18-workspaces-controller-refactor-design.md) | `design` | 架构审计与目标设计：同类 Operator 对标、11 个已核实的结构崩坏 Bug、定量代码异味盘点、重构后包目录树、端到端调用图与 Slice 0–6 落地路线图。 |
| 2026-12-18 | [`2026-12-18-workspaces-ecosystem-scouting-review.md`](2026-12-18-workspaces-ecosystem-scouting-review.md) | `review` | Go 1.27 标准库与生态选型裁决矩阵（立即采用 / 暂缓 / 避坑）、模块级改造映射表与 `go.mod` 依赖清理（`mergo`、`conc`）。 |
| 2026-12-18 | [`2026-12-18-workspaces-api-and-reconcilex-primitives-design.md`](2026-12-18-workspaces-api-and-reconcilex-primitives-design.md) | `design` | 精确的 Go 导出 API 面、单错误 `reconcilex` 控制流，以及跨控制器的 `pkg/k8s/reconcilex` / `volumeclaim` / `conditions` Operator 框架原语演进。 |
| 2026-12-24 | [`2026-12-24-lifecycle-benchmark-note.md`](2026-12-24-lifecycle-benchmark-note.md) | `note` | Workspace 生命周期基准（`make bench-e2e-kwok` / `bench-e2e-kind`）：创建、挂起、唤醒、删除循环的延迟，控制器指标差分，以及按审计日志统计的 manager API 请求。 |
