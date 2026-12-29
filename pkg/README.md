# pkg

Self-contained, reusable Go libraries shared across `rc` binaries and designed to have zero `internal/` imports. Enforced by [`test/arch/boundaries_test.go`](../test/arch/boundaries_test.go) (`make lint-arch`).

Every package here is tested with `-race` and intended to be readable and usable on its own (`go doc ./pkg/<name>`).

## Kubernetes primitives ([`pkg/k8s/`](k8s/README.md))

| Package | Purpose | Docs |
| --- | --- | --- |
| [`k8s/reconcilex`](k8s/reconcilex/) | Phase-table `controller-runtime` reconciler: owned conditions, one status write per pass, expectations, watch indexes | [README](k8s/reconcilex/README.md) |
| [`k8s/runtimedef`](k8s/runtimedef/) | Protobuf `oneof`-compatible `RuntimeClass` capability definitions, built-in presets, and zero-reflection overrides | [README](k8s/runtimedef/README.md) |
| [`k8s/podspec`](k8s/podspec/) | CRD-free builders for `PodSpec`, `Job`, volume/device attachments, and security audits | [README](k8s/podspec/README.md) |
| [`k8s/devicedef`](k8s/devicedef/) | Device driver, endpoint, `ImageVolume` asset, and form-factor union definitions | [README](k8s/devicedef/README.md) |
| [`k8s/volumeclaim`](k8s/volumeclaim/) | Managed PVC naming, resolution, ownership checks, and preflight helpers | [README](k8s/volumeclaim/README.md) |
| [`k8s/resourceclaim`](k8s/resourceclaim/) | Kubernetes DRA (`resource.k8s.io/v1`) `ResourceClaimTemplate` merging, attachment, and hashing | [README](k8s/resourceclaim/README.md) |
| [`k8s/holdset`](k8s/holdset/) | Annotation-backed CAS holder sets and irreversible deletion fences | [README](k8s/holdset/README.md) |
| `k8s/conditions` | Pure `metav1.Condition` helpers and `BlockedError` | `go doc ./pkg/k8s/conditions` |
| `k8s/podresize` | Pod in-place resize and container QoS classification helpers | `go doc ./pkg/k8s/podresize` |
| `k8s/k8sutils` | DNS-1123 name formatting (`FormatDNS1123With*`) and generic `DeepCopySlice` | `go doc ./pkg/k8s/k8sutils` |

## Networking, security & data-plane protocols

| Package | Purpose | Docs |
| --- | --- | --- |
| [`pki/zerotrust`](pki/zerotrust/) | Provider-agnostic workload identity mTLS abstractions and dynamic TLS config reloading | [README](pki/zerotrust/README.md) |
| [`tlsmux`](tlsmux/) | Single-port TLS termination, ALPN fast-path, `PeekedConn` byte-prefix routing, and HTTP fallback | [README](tlsmux/README.md) |
| [`echox`](echox/) | Generic Echo v5 `Response` wrappers (`JSON`, `NoContent`, `Bytes`) and ConnectRPC / `http.Handler` mounting | [README](echox/README.md) |
| [`opshttp`](opshttp/) | Dedicated operational HTTP server for `/healthz`, `/debug/pprof/`, and `/metrics` | [README](opshttp/README.md) |
| [`apierrors`](apierrors/) | Protocol-agnostic canonical `*apierrors.Error` (HTTP status, canonical code, headers, cause wrapping) | [README](apierrors/README.md) |
| `netx` | Exponential-backoff `net.Listener.Accept` retry loop (`failsafe-go`) | `go doc ./pkg/netx` |
| `ratelimit` | Bandwidth limiters, throttled writers, and client IP extraction | `go doc ./pkg/ratelimit` |
| `sshproto` | Shared mTLS SSH constants (`DefaultPort`, `ProtocolALPN`) and OpenSSH host/authorized-key helpers | `go doc ./pkg/sshproto` |
| `envd` | E2B `envd` wire constants, REST types, signed file URLs, and HTTP heuristic matcher | `go doc ./pkg/envd` |
| `execd` | OpenSandbox `execd` wire constants, SSE/command/file types, glob helpers, and HTTP heuristic matcher | `go doc ./pkg/execd` |

## Configuration, code generation & docs tooling

| Package | Purpose | Docs |
| --- | --- | --- |
| [`cfval`](cfval/) | Typed layered configuration with per-field source provenance and `cfvalgen` code generator | [README](cfval/README.md) |
| [`metadatagen`](metadatagen/) | Generates Go constants, catalogs, and Markdown docs from `apis/metadata/*.yaml` | [README](metadatagen/README.md) |
| [`refdoc`](refdoc/) | VitePress-safe Markdown renderers for CRD schemas (`crddoc`), Cobra CLIs (`clidoc`), and Helm values (`helmdoc`) | [README](refdoc/README.md) |
| [`fstat`](fstat/) | Static Go call/type graph analyzer that emits Mermaid diagrams | [README](fstat/README.md) |

## Runtime, storage & device tooling

| Package | Purpose | Docs |
| --- | --- | --- |
| [`needy`](needy/) | Runtime environment dependency profile definitions and installers | [README](needy/README.md) |
| [`x86sim`](x86sim/) | Typed CLI command builder, state/cache helpers, and process-boundary client for rootless `x86sim` Apple simulators | [README](x86sim/README.md) |
| [`blockdev`](blockdev/) | ext4 format, mount, resize, and unmount helpers for raw Block PVC devices | [README](blockdev/README.md) |
| [`cdi/dind/nvidia`](cdi/dind/nvidia/) | Zero-CGo CNCF CDI spec generator for NVIDIA GPUs and HAMi-core vGPU inside DinD sidecars | [README](cdi/dind/nvidia/README.md) |
| [`filecopy`](filecopy/) | Stdlib tar-stream file and directory copy utilities | [README](filecopy/README.md) |
| `aws` | Prefix-scoped S3 STS credentials and prefix deletion (used only via `internal/objects/workspaces/archive/s3archive`) | `go doc ./pkg/aws` |

## General Go building blocks

| Package | Purpose | Docs |
| --- | --- | --- |
| [`syncx`](syncx/) | `Semaphore`, close-safe `Queue[T]`, and singleflight-coalesced `Poller[T]` | [README](syncx/README.md) |
| [`output`](output/) | Structured CLI output formatters (aligned tables, JSON, YAML) | [README](output/README.md) |
| [`telemetry`](telemetry/) | OpenTelemetry SDK bootstrap, environment parsing, and W3C `traceparent` helpers | [README](telemetry/README.md) |
| `cliargs` | Stdlib-only GNU-style `--flag=value` builder and pflag-compatible `Lookup` | `go doc ./pkg/cliargs` |
| [`utils/`](utils/README.md) | Canonical JSON SHA-256 (`digest`), human duration formatting (`humantime`), stable YAML (`yamlx`) | [README](utils/README.md) |

## Package rules

- **No `internal/` imports.** Packages in `pkg/` may depend only on the standard library, third-party modules, `apis/`, or other `pkg/` packages.
- **Test with `-race`.** Run `go test -race ./pkg/...` after changes.
