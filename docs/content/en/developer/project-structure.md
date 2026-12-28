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

This page explains how to find your way around the repository. Click a
directory to open it. The full annotated layout is in "Project Structure" in
[`AGENTS.md`](../../../../AGENTS.md).

<FileTree :nodes="tree" label="Repository layout" />

## Where does my change go?

| You want to | Look in |
| --- | --- |
| Add or change a CRD field | `apis/kubernetes/<group>/v1alpha1/*_types.go`, then `make manifests generate` |
| Change how a controller reacts | `internal/controllers/<group>/<obj>/`, start with `controller.go`; see [reconcilex](tools/reconcilex.md#add-a-controller) |
| Add planning logic shared by controllers and `rcctl` | `internal/objects/<group>/` |
| Read or build Kubernetes objects | `internal/models/<objs>/` |
| Change what runs inside a Workspace Pod | `internal/rckube/` and `cmd/rc-kube/` |
| Change the Pod spec the manager renders | `internal/k8s/podspec/` |
| Add an `rcctl` command | `internal/rcctl/commands/<noun>/` |
| Add a label or annotation | `apis/metadata/*.yaml`, see [metadatagen](tools/metadatagen.md) |
| Add a manager configuration field | `internal/managerconfig/types.go`, see [cfval](tools/cfval.md) |
| Write a reusable helper | Check `pkg/` first; the table in `AGENTS.md` lists every package |

Do not move files. Kubebuilder expects them in fixed places.

## Package naming

The three domain tiers use different package names, so a reader can tell
them apart from the import alone.

| Path | Package name | Example |
| --- | --- | --- |
| `internal/controllers/<group>/<obj>` | `<obj>ctrl` | `workspacectrl`, `worktreectrl` |
| `internal/objects/<group>` | `<group>`, imported as an alias | `configobj`, `deviceobj`, `repoobj`, `workspaceobj` |
| `internal/objects/<group>/<obj>` | singular `<obj>` | `workspace`, `runtimedefinition` |
| `internal/models/<objs>` | plural `<objs>` | `homepvcs`, `runtimepods` |

Rules that go with the names:

- API versions live only in `apis/`. `internal/objects` has no version
  directories.
- A model function takes a cached `client.Client`, and a live `client.Reader`
  only where a read must bypass the cache. Models never import `objects`,
  `controllers`, or another model.
- No package or import alias is named `runtime` or `pod`. Name it after what
  it models, such as `rckube` or `workspacepod`.
- Inside a controller package, file names follow the layout in
  [Contributing](contributing.md#code-style-essentials).

## Process zones

Every package belongs to one zone by its path. The longest matching path
prefix decides the zone. A zone may import only what its rules allow.
`test/arch/boundaries_test.go` holds the zones, rules, and exceptions as data,
and `make lint` runs it through `make lint-arch`
(`go test -count=1 ./test/arch`).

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

An arrow means "may import". Every zone may also import `public`; those
arrows are left out. P1 to P4, P6, and P10 are allow lists. P5, P7, and P8 are
deny lists, so the diagram shows their main edges only. The rules in the
test:

| Rule | Zone | What it enforces |
| --- | --- | --- |
| P1, P2 | common | Imports only `common` and `public`. No `os/exec`, `net`, `net/http`, client-go, controller-runtime, or gRPC. |
| P3 | rckube | Imports only `common`, `rckube`, and `public`. |
| P4 | Pod-side datad | Imports only `common`, `rckube`, Pod-side `datad`, and `public`. |
| P5 | manager-side datad | Does not import `rckube` or Pod-side `datad`. |
| P6 | k8s | Imports only `common`, `k8s`, and `public`. |
| P7 | domain | Does not import `rckube`, `datad`, or `rcctl`. `objects` does not import controllers or manager wiring; `models` does not import controllers, objects, or other models. |
| P8 | rcctl | May import `objects`, but not controllers, metrics, the manager configuration, models, or Pod-side code. |
| P10 | public | `pkg` and `apis` import nothing under `internal/`. |

The test also checks the full dependency set of each binary:

| Rule | Binary | Links |
| --- | --- | --- |
| B1 | `cmd/rc-kube` | Only `common`, `rckube`, Pod-side `datad`, and `public` |
| B2 | `cmd/rc-manager` | Not `rckube`, Pod-side `datad`, or `rcctl` |
| B3 | `cmd/rcctl` | Not controllers, Pod-side code, the gateway, or the AWS SDK |
| B4 | `cmd/rc-kube` | No Pod exec clients |

The graph is checked for `linux`, `darwin`, and `windows`, with the
`integration`, `e2e`, `e2e_kwok`, and `ownershipgc` build tags, because build
tags change import edges.

> [!IMPORTANT]
> A new top-level `internal/` directory needs a zone in the test. An exception
> needs a reason. An exception that no longer matches any import fails the
> test, so the list can only shrink.

`make arch-metrics` runs the same check and then reports dependency graph
statistics and cognitive complexity hotspots.

## The enva module

`enva/` is a separate Go module (`github.com/nekomeowww/rc/enva`) and must not
import anything from rc. rc requires it through a `replace` directive in
`go.mod` and through the root `go.work`. `./...` in one module never reaches
the other, so use the Makefile: `make fmt vet test lint` cover both modules
(`GO_MODULES := . enva`).
