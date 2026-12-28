<script setup>
import FileTree from '../../../.vitepress/components/developer/FileTree.vue'

const tree = [
  {
    name: 'cmd/',
    desc: 'Entry points of the three binaries',
    open: true,
    children: [
      { name: 'rc-manager/', desc: 'Manager: registers controllers, webhooks, and the Sandbox Gateway' },
      { name: 'rc-kube/', desc: 'In-Pod runtime daemon and its subcommands' },
      { name: 'rcctl/', desc: 'The user-facing CLI' },
    ],
  },
  {
    name: 'apis/',
    desc: 'Public API types',
    children: [
      {
        name: 'kubernetes/',
        desc: 'CRD schemas with +kubebuilder markers, by API group',
        children: [
          { name: 'configs/', desc: 'Credential, AgentCredential, RuntimeDefinition' },
          { name: 'devices/', desc: 'Device, DeviceDefinition, DeviceWarmPool' },
          { name: 'repositories/', desc: 'Repository, Worktree, RepositorySync, execs' },
          { name: 'workspaces/', desc: 'Workspace, WorkspaceEnvironment, WorkspaceWarmPool, Actor, execs' },
          { name: 'metadata/', desc: 'Generated label and annotation constants' },
        ],
      },
      { name: 'metadata/', desc: 'Label and annotation registry (YAML), input of metadatagen' },
      { name: 'proto/', desc: 'Protobuf sources' },
      { name: 'sdk/', desc: 'Generated Go SDK' },
      { name: 'openapi/', desc: 'OpenAPI documents' },
    ],
  },
  {
    name: 'internal/',
    desc: 'Private packages, split into process zones',
    open: true,
    children: [
      {
        name: 'controllers/',
        desc: 'Reconcilers by API group, built on reconcilex (package <obj>ctrl)',
        children: [
          { name: 'configs/', desc: 'agentcredential, credential, runtimedefinition, secretsready' },
          { name: 'devices/', desc: 'device, devicedefinition, devicewarmpool' },
          { name: 'needy/', desc: 'actor, daemon' },
          { name: 'repositories/', desc: 'repository, worktree, repositorysync, execs, shared helpers' },
          { name: 'workspaces/', desc: 'workspace, environment, exec, warmpool' },
        ],
      },
      {
        name: 'objects/',
        desc: 'Domain logic and lifecycle helpers by API group (package <group>)',
        children: [
          { name: 'configs/', desc: 'Imported as configobj' },
          { name: 'devices/', desc: 'Imported as deviceobj' },
          { name: 'repositories/', desc: 'Imported as repoobj; volumeaccess, worktree' },
          { name: 'workspaces/', desc: 'Imported as workspaceobj; archive, needy' },
        ],
      },
      { name: 'models/', desc: 'Stateless Kubernetes data access and builders (plural package names)' },
      { name: 'managerconfig/', desc: 'Manager configuration store, layering, per-workload resolution' },
      {
        name: 'common/',
        desc: 'Wire contract shared by rc-manager, rc-kube, and rcctl',
        children: [
          { name: 'podlayout/', desc: 'rc-kube filesystem and endpoint layout per GOOS' },
          { name: 'podmanifest/', desc: 'Ports, paths, and subcommand names written into Pods' },
          { name: 'lifecycle/', desc: 'Lifecycle action wire form' },
          { name: 'process/', desc: 'Process, activation, environment, and service wire types' },
        ],
      },
      {
        name: 'rckube/',
        desc: 'Everything rc-kube runs in the Pod',
        children: [
          { name: 'supervisor/', desc: 'Process Supervisor, control socket, history, services' },
          { name: 'module/', desc: 'Module host, registration, probes, claims' },
          { name: 'dockerd/', desc: 'The docker Module' },
          { name: 'gpucdi/', desc: 'The gpu-cdi Module' },
        ],
      },
      {
        name: 'datad/',
        desc: 'datad, the data plane of sandboxes',
        children: [
          { name: 'gateway/', desc: 'Manager-side Sandbox Gateway' },
          { name: 'envdserver/', desc: 'Pod-side E2B envd server' },
          { name: 'execdserver/', desc: 'Pod-side OpenSandbox execd server' },
          { name: 'sshserver/', desc: 'Pod-side SSH server' },
          { name: 'sandbox/', desc: 'Pod-side sandbox server' },
          { name: 'dataplane/', desc: 'Wiring of the Pod-side servers' },
        ],
      },
      {
        name: 'k8s/',
        desc: 'Kubernetes code that knows the rc wire contract',
        children: [
          { name: 'podspec/', desc: 'Pod rendering and OS placement' },
          { name: 'podexec/', desc: 'Pod exec client of the rc-kube process bridge' },
        ],
      },
      { name: 'rcctl/', desc: 'rcctl commands, shared CLI helpers, clients, kubeconfig, audit' },
      { name: 'metrics/', desc: 'Manager-only OpenTelemetry metrics' },
      { name: 'version/', desc: 'Build version, set with -ldflags -X' },
      { name: 'testutil/', desc: 'Shared unit-test fixtures' },
    ],
  },
  {
    name: 'pkg/',
    desc: 'Self-contained shared packages; import nothing from internal/',
    children: [
      { name: 'k8s/', desc: 'reconcilex, conditions, holdset, podspec, volumeclaim, and more' },
      { name: 'cfval/', desc: 'Typed configuration values and the cfvalgen generator' },
      { name: 'metadatagen/', desc: 'Label and annotation registry generator' },
      { name: 'refdoc/', desc: 'Renderers of the docs Reference pages' },
      { name: 'tlsmux/', desc: 'TLS termination and protocol multiplexing' },
      { name: 'syncx/', desc: 'Semaphore, close-safe Queue, coalesced Poller' },
    ],
  },
  { name: 'enva/', desc: 'Separate Go module: detects, plans, builds, and activates environments' },
  { name: 'charts/rc/', desc: 'Helm chart' },
  {
    name: 'config/',
    desc: 'Kustomize manifests',
    children: [
      { name: 'crd/bases/', desc: 'Generated CRDs (do not edit)' },
      { name: 'rbac/', desc: 'role.yaml is generated (do not edit)' },
      { name: 'samples/', desc: 'Example CRs (edit these)' },
      { name: 'manager/', desc: 'Manager Deployment' },
    ],
  },
  {
    name: 'docs/',
    desc: 'This VitePress site and design records',
    children: [
      { name: 'content/', desc: 'Published pages, en/ and zh-Hans/' },
      { name: 'adr/', desc: 'Architecture decision records' },
      { name: 'design/', desc: 'Design notes' },
      { name: 'ai/references/', desc: 'Active specs, plans, handoffs, and evidence' },
    ],
  },
  {
    name: 'test/',
    desc: 'Suites that span packages',
    children: [
      { name: 'e2e/', desc: 'Kind e2e suite (build tag e2e)' },
      { name: 'e2e/kwok/', desc: 'kwok e2e suite (build tag e2e_kwok)' },
      { name: 'arch/', desc: 'Import boundary test (make lint-arch)' },
      { name: 'utils/', desc: 'e2e helpers and the benchmark driver' },
    ],
  },
  {
    name: 'hack/',
    desc: 'Scripts for builds, checks, and CI',
    children: [
      { name: 'check-test-layout.sh', desc: 'Test file name check (make check-test-layout)' },
      { name: 'test-runner-reaping.sh', desc: 'PID 1 reaping check of a runner image' },
      { name: 'refdocs/', desc: 'Generates the CRD and Helm reference pages' },
      { name: 'ci/', desc: 'Image build helpers for CI' },
    ],
  },
  { name: 'docker/', desc: 'Dockerfiles of the controller, rc-kube, and runner images' },
  { name: '.alint/', desc: 'alint rules and fixtures' },
  { name: 'Makefile', desc: 'Build, test, lint, and deploy targets' },
]
</script>

# Project Structure

Interactive directory map, package naming tiers, and import boundaries for the rc repository. Expand any directory below; see "Project Structure" in [`AGENTS.md`](../../../../AGENTS.md) for the complete annotated listing.

<FileTree :nodes="tree" label="Repository layout" />

## Where does my change go? {#where-does-my-change-go}

| Goal | Location |
| --- | --- |
| Add or change a <KubernetesCRD /> field | `apis/kubernetes/<group>/v1alpha1/*_types.go`, then run `make manifests generate` |
| Change how a controller reacts | `internal/controllers/<group>/<obj>/` (start in `controller.go`; see [reconcilex](tools/reconcilex.md#add-a-controller)) |
| Add planning logic shared by controllers and <Rcctl /> | `internal/objects/<group>/` |
| Read or build <Kubernetes /> objects | `internal/models/<objs>/` |
| Change what runs inside a <RcWorkspacePod /> | `internal/rckube/` and `cmd/rc-kube/` |
| Change the <KubernetesPod /> spec rendered by the manager | `internal/k8s/podspec/` |
| Add an <Rcctl /> command | `internal/rcctl/commands/<noun>/` |
| Add a label or annotation | `apis/metadata/*.yaml` ([metadatagen](tools/metadatagen.md)) |
| Add a manager configuration field | `internal/managerconfig/types.go` ([cfval](tools/cfval.md)) |
| Write a reusable helper | Check `pkg/` first (cataloged in `AGENTS.md`) |

Do not move scaffolded files; Kubebuilder expects them at fixed paths.

## Package naming {#package-naming}

The three domain tiers use distinct package-naming conventions so callers can tell them apart from the import path alone:

| Path | Package name | Example |
| --- | --- | --- |
| `internal/controllers/<group>/<obj>` | `<obj>ctrl` | `workspacectrl`, `worktreectrl` |
| `internal/objects/<group>` | `<group>`, imported with canonical alias | `configobj`, `deviceobj`, `repoobj`, `workspaceobj` |
| `internal/objects/<group>/<obj>` | singular `<obj>` | `workspace`, `runtimedefinition` |
| `internal/models/<objs>` | plural `<objs>` | `homepvcs`, `runtimepods` |

Companion rules:

- **API versions stay in `apis/`:** `internal/objects/` has no version subdirectories.
- **Models stay stateless and leaf-level:** Model functions take a cached `client.Client`, and a live `client.Reader` only when a read must bypass the cache. Models never import `objects`, `controllers`, or sibling models.
- **No `runtime` or `pod` names:** Never name a package or import alias `runtime` or `pod`; name it for what it models (e.g., `rckube`, `workspacepod`).
- **Controller file layout:** Files inside each controller package follow [Code style essentials](contributing.md#code-style-essentials).

## Process zones {#process-zones}

Every package belongs to a single process zone determined by its longest matching path prefix. Zones enforce strict import rules defined as data in `test/arch/boundaries_test.go` and verified by `make lint` via `make lint-arch` (`go test -count=1 ./test/arch`).

```mermaid
flowchart BT
  common["common<br/>internal/common, internal/version"]
  public["public<br/>pkg, apis"]
  rckube["rckube<br/>internal/rckube"]
  datadpod["Pod-side datad<br/>internal/datad"]
  k8s["k8s<br/>internal/k8s"]
  gateway["manager-side datad<br/>internal/datad/gateway"]
  domain["domain<br/>controllers, objects, models,<br/>managerconfig, metrics"]
  rcctl["rcctl<br/>internal/rcctl"]
  common --> public
  rckube --> common
  datadpod --> rckube
  datadpod --> common
  k8s --> common
  gateway --> common
  gateway --> k8s
  domain --> k8s
  domain --> common
  rcctl --> k8s
  rcctl -- "objects only" --> domain
  class common,public storage
  class rckube,datadpod workspace
  class gateway gateway
  class domain repo
  class k8s env
  class rcctl client
```

Arrows mean "may import"; edges to `public` are omitted since every zone may import it. P1–P4, P6, and P10 are allowlists; P5, P7, and P8 are denylists (the diagram shows their primary edges only).

| Rule | Zone | Constraint |
| --- | --- | --- |
| P1, P2 | `common` | Imports only `common` and `public`. No `os/exec`, `net`, `net/http`, `client-go`, `controller-runtime`, or gRPC. |
| P3 | `rckube` | Imports only `common`, `rckube`, and `public`. |
| P4 | Pod-side `datad` | Imports only `common`, `rckube`, Pod-side `datad`, and `public`. |
| P5 | Manager-side `datad` | Cannot import `rckube` or Pod-side `datad`. |
| P6 | `k8s` | Imports only `common`, `k8s`, and `public`. |
| P7 | `domain` | Cannot import `rckube`, `datad`, or `rcctl`. `objects` cannot import controllers or manager wiring; `models` cannot import controllers, `objects`, or sibling models. |
| P8 | `rcctl` | May import `objects`, but not controllers, `metrics`, `managerconfig`, `models`, or Pod-side code. |
| P10 | `public` | `pkg/` and `apis/` cannot import anything under `internal/`. |

Binary link-graph rules:

| Rule | Binary | Constraint |
| --- | --- | --- |
| B1 | `cmd/rc-kube` | Links only `common`, `rckube`, Pod-side `datad`, and `public` |
| B2 | `cmd/rc-manager` | Excludes `rckube`, Pod-side `datad`, and `rcctl` |
| B3 | `cmd/rcctl` | Excludes controllers, Pod-side code, the gateway, and the AWS SDK |
| B4 | `cmd/rc-kube` | Excludes <KubernetesPod /> exec clients |

Verification scope:

- **Cross-OS & build tags:** `lint-arch` evaluates the import graph across `linux`, `darwin`, and `windows` with build tags `integration`, `e2e`, `e2e_kwok`, and `ownershipgc`, since tags alter import edges.
- **Complexity metrics:** `make arch-metrics` runs the same boundary check and reports dependency-graph statistics plus cognitive complexity hotspots.

> [!IMPORTANT]
> Any new top-level directory under `internal/` requires a zone entry in `test/arch/boundaries_test.go`, and any exception requires a written justification. Stale exceptions that no longer match an import fail the test, ensuring the exception list only shrinks.

## The enva module {#the-enva-module}

The <RcEnva /> directory (`enva/`) is a standalone <TechGo /> module (`github.com/nekomeowww/rc/enva`) designed to split into its own repository:

- **One-way dependency:** `enva/` must not import anything from rc; the root module consumes it via `replace` in `go.mod` and the root `go.work`.
- **Running commands across both modules:** `./...` in one module never traverses the other. Use Makefile targets (`make fmt vet test lint`), which iterate over `GO_MODULES := . enva`.
