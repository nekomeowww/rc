# cdi/dind/nvidia

`pkg/cdi/dind/nvidia` is a zero-CGo CNCF Container Device Interface (CDI) spec generator for Docker-in-Docker sidecars. It discovers NVIDIA GPU device nodes, host driver libraries, and HAMi-core vGPU enforcement files visible inside a container and writes a CDI YAML spec (by default `/etc/cdi/nvidia.yaml`) so nested Docker containers can request GPUs via `--device nvidia.com/gpu=all`.

```go
import "github.com/nekomeowww/rc/pkg/cdi/dind/nvidia"
```

## Key functions

| Symbol | Purpose |
| --- | --- |
| `Discover(rootDir, environ)` | Scans `rootDir` and `environ` for NVIDIA device nodes, driver libraries, and HAMi vGPU files, returning a `*specs.Spec` and whether any GPU resources were found. |
| `EnsureSpec(rootDir, outputPath, environ)` | Runs `Discover` and atomically writes the rendered CDI YAML to `outputPath` (typically `DefaultOutputPath = "/etc/cdi/nvidia.yaml"`). |

## Usage

```go
written, err := nvidia.EnsureSpec("/", nvidia.DefaultOutputPath, os.Environ())
if err != nil {
    return err
}
```

## Boundaries

- Zero CGo and zero NVIDIA NVML bindings — safe for static cross-compilation in `rc-kube`.
- In-Pod `gpu-cdi` module lifecycle lives in `internal/rckube/gpucdi`.
- Full API reference: `go doc -all ./pkg/cdi/dind/nvidia`.
