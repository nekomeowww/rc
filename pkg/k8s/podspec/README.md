# podspec

`pkg/k8s/podspec` provides pure, composable Kubernetes builders for `PodSpec`, `Job`, container volume/device attachments, and Pod security auditing without `rc` CRD coupling.

```go
import "github.com/nekomeowww/rc/pkg/k8s/podspec"
```

## Key primitives

- **Typed volume declarations (`VolumeDecl`)**: Declare a volume once (`PVC`, `EmptyDir`, `Tmpfs`, `ConfigMap`, `Secret`, `HostPath`, `Image`, `Projected`, or `FromVolume`) and mount it into one or more containers with `MountOption` helpers (`ReadOnly()`, `SubPath(...)`, `Propagation(...)`). The builder deduplicates volumes on the resulting `PodSpec`.
- **Declarative `Pod` and `Job` builders (`NewPod`, `NewJob`)**: Assemble containers, init containers, scheduling constraints (`Scheduling`), and attachments (`Attachment`) in a single pass.
- **Security audit (`Audit`)**: Inspects a rendered `corev1.PodSpec` and returns an `AuditSummary` (including `HostPathAudit` and privilege findings) so tests and controllers can assert Pod security invariants explicitly.

## Usage

```go
homeVol := podspec.PVC("home", "workspace-home-pvc")
cfgVol := podspec.ConfigMap("cfg", "runner-config", podspec.WithConfigMapOptional(false))

podSpec, err := podspec.NewPod(func(p *podspec.Pod) {
    p.Container("runner", "ghcr.io/example/runner:latest", func(c *podspec.Container) {
        c.Mount(homeVol, "/home/dev")
        c.Mount(cfgVol, "/etc/runner", podspec.ReadOnly())
    })
}).BuildSpec()
if err != nil {
    return err
}

summary := podspec.Audit(podSpec)
```

## Boundaries

- `pkg/k8s/podspec` knows only standard `k8s.io/api/core/v1` and `batch/v1` types; it has no knowledge of `rc-kube` flags, paths, or CRDs.
- `rc`-specific Pod rendering (injecting `rc-kube`, Worktree mounts, environments, and OS placement) sits one layer up in `internal/k8s/podspec`.
- Full API reference: `go doc -all ./pkg/k8s/podspec`.
