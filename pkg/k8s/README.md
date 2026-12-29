# pkg/k8s

Pure Kubernetes and `controller-runtime` primitives with no `rc` CRD coupling and no `internal/` imports.

| Package | Purpose | Guide |
| --- | --- | --- |
| [`reconcilex`](reconcilex/) | Phase-table reconciler with owned conditions, derived `Ready`, single status write per pass, expectations, and watch indexes | [README](reconcilex/README.md) |
| [`runtimedef`](runtimedef/) | Protobuf `oneof`-compatible `RuntimeClass` capability definitions, built-in presets, validation, and zero-reflection overrides | [README](runtimedef/README.md) |
| [`podspec`](podspec/) | Builders for `PodSpec`, `Job`, volume and device attachments, and Pod security audits | [README](podspec/README.md) |
| [`devicedef`](devicedef/) | Device driver configurations, endpoint declarations, `ImageVolume` assets, and form-factor unions | [README](devicedef/README.md) |
| [`volumeclaim`](volumeclaim/) | Managed PVC naming, resolution, ownership guards, and preflight checks | [README](volumeclaim/README.md) |
| [`resourceclaim`](resourceclaim/) | Kubernetes DRA (`resource.k8s.io/v1`) `ResourceClaimTemplate` construction, merging, container attachment, and hashing | [README](resourceclaim/README.md) |
| [`holdset`](holdset/) | Annotation-backed CAS holder sets and irreversible deletion fences for coordinating shared K8s objects | [README](holdset/README.md) |
| `conditions` | Pure `metav1.Condition` read/update helpers and `BlockedError` (`Block`, `BlockFor`, `AsBlockedError`) | `go doc ./pkg/k8s/conditions` |
| `podresize` | Pod in-place resource resize classification and container QoS helpers | `go doc ./pkg/k8s/podresize` |
| `k8sutils` | DNS-1123 name formatting (`FormatDNS1123With`, `FormatDNS1123WithSuffix`) and generic `DeepCopySlice` | `go doc ./pkg/k8s/k8sutils` |

Run tests across all Kubernetes primitives:

```sh
go test -race ./pkg/k8s/...
```
