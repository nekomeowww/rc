# resourceclaim

`pkg/k8s/resourceclaim` provides pure Kubernetes Dynamic Resource Allocation (DRA, `resource.k8s.io/v1`) helpers for building deterministic `ResourceClaimTemplate` objects, merging synthesized and user-supplied Pod claims, attaching claims to containers, and hashing claim specs without `rc` CRD coupling.

```go
import "github.com/nekomeowww/rc/pkg/k8s/resourceclaim"
```

## Key functions

| Function | Purpose |
| --- | --- |
| `BuildGPUTemplate(spec)` | Constructs a deterministic `resourcev1.ResourceClaimTemplate` from a `GPUTemplateSpec`. |
| `PlanForPod(in)` | Computes the full `PodPlan` (template, Pod-level `ResourceClaims`, container claim references, and canonical hashes) from a `PodPlanInput`. |
| `MergeForPod(synthesized, userClaims)` | Merges a controller-synthesized claim with user-supplied `PodResourceClaim` entries while detecting name collisions. |
| `ForContainers(podClaims)` / `AttachToContainer(c, claims)` | Derives container-level `corev1.ResourceClaim` references and attaches them to a container's `Resources.Claims`. |
| `Parse(raw)` / `ParseList(items)` | Parses CLI or config claim strings into `corev1.PodResourceClaim` values. |
| `ComputeSpecHash(spec)` / `HashForPod(podClaims)` | Computes stable SHA-256 digests (`pkg/utils/digest`) for change detection and immutable template recreation. |

## Boundaries

- Pure Kubernetes `corev1` + `resource.k8s.io/v1` helpers; no Kubernetes client calls and no `internal/` imports.
- Controller-side template CRUD lives in `internal/models/gpuresourceclaims`.
- Full API reference: `go doc -all ./pkg/k8s/resourceclaim`.
