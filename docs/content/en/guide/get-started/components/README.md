<script setup>
import ComponentGrid from '../../../../../.vitepress/components/components-list/ComponentGrid.vue'
import { componentNodeDetails } from '../../../../../.vitepress/components/components-list/nodeDetails'
import { provideMermaidDetails } from '../../../../../.vitepress/components/shared/mermaidDetails'

const sourceBase = 'https://github.com/nekomeowww/rc/tree/main'

const labels = {
  kinds: {
    binary: 'binary',
    package: 'package',
    module: 'Go module',
    integration: 'integration',
  },
  does: 'What it does',
  talks: 'Talks to',
  readMore: 'Read more',
  source: 'Source',
  close: 'Close',
  open: 'Show details of',
}

const groups = [
  {
    id: 'control-plane',
    title: 'Control plane',
    hint: 'Runs in the manager namespace alongside the Kubernetes API server.',
    icon: 'i-lucide-server-cog',
    items: [
      {
        icon: 'i-lucide-server-cog',
        name: 'rc-manager',
        role: 'Control-plane controllers that reconcile rc resources into Pods, PVCs, Jobs, and Secrets.',
        kind: 'binary',
        path: 'cmd/rc-manager',
        does: 'Runs the controllers for the `configs`, `workspaces`, `repositories`, and `devices` API groups. Reads cluster-wide defaults from the `rc-manager-config` ConfigMap, with manager CLI flags taking precedence. Registers no admission webhooks; validation is handled by CRD schemas and controllers, with errors reported as status conditions.',
        talks: 'The Kubernetes API server; Workspace Pods via Pod exec and the `rc-kube` process bridge; the needy daemon using an admin token; and S3 and STS when storage archiving is enabled.',
        links: [
          { text: 'Components: rc-manager', link: '../../../configuration/components.md#rc-manager' },
          { text: 'Manager config', link: '../../../configuration/manager-config.md' },
          { text: 'rc-manager reference', link: '../../../reference/cli/rc-manager.md' },
        ],
      },
      {
        icon: 'i-lucide-shield-check',
        name: 'Sandbox Gateway',
        role: 'Optional public entry point for E2B, OpenSandbox, and SSH clients.',
        kind: 'package',
        path: 'internal/datad/gateway',
        does: 'Validates Workspace access tokens (or signed `/files` URLs), resolves the target Workspace Pod, and proxies requests over mTLS. Deployed as a separate Deployment (`<release>-data-plane-gateway`) running the manager image with `/manager data-plane-gateway`.',
        talks: 'External clients over HTTP, SSH, or a multiplexed TLS port; the Kubernetes API server (read-only); and `datad` servers inside Workspace Pods, which accept only the gateway\'s SPIFFE ID.',
        links: [
          { text: 'datad prerequisites', link: '../../connect/data-plane.md' },
          { text: 'Sandbox Gateway & mTLS', link: '../../operate/security/sandbox-gateway.md' },
          { text: 'Components: Sandbox Gateway', link: '../../../configuration/components.md#data-plane-gateway' },
        ],
      },
      {
        icon: 'i-lucide-bot',
        name: 'Actor',
        role: 'Schedules needy on Kubernetes: one daemon per namespace and one runner Pod per Actor.',
        kind: 'package',
        path: 'internal/objects/workspaces/needy',
        does: 'needy executes a driving program, such as a coding agent, inside a networkless Firecracker VM. rc builds the daemon, bridge, and runner Pods, backed by controllers in `internal/controllers/needy` and the daemon API client in `pkg/needy`. Disabled when `needy.image` is empty.',
        talks: 'Runner Pods dial the daemon, the manager calls the daemon API, and Actor commands dispatch to executor Workspaces.',
        links: [
          { text: 'Components: needy Actors', link: '../../../configuration/components.md#needy-actors' },
          { text: 'Actor reference', link: '../../../reference/crds/workspaces/actor.md' },
        ],
      },
      {
        icon: 'i-lucide-archive',
        name: 'Storage archive',
        role: 'Archives the home volume of a stopped Workspace and restores it on restart.',
        kind: 'package',
        path: 'internal/objects/workspaces/archive',
        does: 'Plans archive and restore workflows across three formats: `kopia` (file-level snapshots in S3), `ext4-block` (compressed allocated ext4 blocks in S3), and `volume-snapshot` (CSI VolumeSnapshots). `s3archive` is the only package in the repository that links the AWS SDK.',
        talks: 'The manager creates archive and restore Jobs. S3 Jobs write using prefix-scoped STS credentials; `volume-snapshot` relies on the cluster\'s CSI driver.',
        links: [
          { text: 'Storage archive', link: '../../operate/storage-archive.md' },
        ],
      },
      {
        icon: 'i-lucide-microchip',
        name: 'Resource & GPU',
        role: 'Translates Workspace GPU requests into Pod resource or DRA specifications.',
        kind: 'package',
        path: 'internal/objects/workspaces/gpu.go',
        does: 'Under `gpu.mode: Extended`, requests extended resources such as `nvidia.com/gpu` for the NVIDIA device plugin or HAMi. Under `DRA`, creates a Workspace-owned ResourceClaimTemplate via `pkg/k8s/resourceclaim`.',
        talks: 'The cluster\'s GPU device plugin or DRA driver, and the `gpu-cdi` Module when GPUs are passed through to the Docker sidecar.',
        links: [
          { text: 'GPUs', link: '../../deploy/features/gpu.md' },
        ],
      },
    ],
  },
  {
    id: 'in-the-pod',
    title: 'In the Pod',
    hint: 'Runs inside each Workspace or Device Pod within user namespaces.',
    icon: 'i-lucide-box',
    items: [
      {
        icon: 'i-lucide-gauge',
        name: 'Pod supervisor',
        code: 'rc-kube',
        role: 'In-Pod runtime daemon managing processes, Modules, health checks, and lifecycle hooks.',
        kind: 'binary',
        path: 'cmd/rc-kube',
        does: 'Serves as the entry point for every Linux Workspace Pod and Device Pod. Reads the Pod Manifest and runs the Modules assigned to its container: process supervision, lifecycle actions, shell activation, edit sessions, and the health listener. In the Docker sidecar, it runs the `docker` and `gpu-cdi` Modules. `rc-kube modules --probe` reports the capabilities active in the Pod.',
        talks: 'Listens on a local control socket reached by the manager and `rcctl` via Pod exec (`rc-kube process ...`). Mounted read-only from `runtime.rcKubeImage` via an ImageVolume so runner images need no modifications.',
        links: [
          { text: 'Components: rc-kube', link: '../../../configuration/components.md#rc-kube' },
          { text: 'rc-kube reference', link: '../../../reference/cli/rc-kube.md' },
        ],
      },
      {
        icon: 'i-lucide-layers',
        name: 'Environment builder',
        code: 'enva',
        role: 'Detects, plans, builds, and activates EnvSpecs.',
        kind: 'module',
        path: 'enva',
        does: 'A standalone Go module with zero imports from rc. Detects repository toolchains, plans installations, executes build steps, captures filesystem diffs as OCI layers, and activates environments in shells. Invoked inside `rc-kube` via `rc-kube env build` (prepare, run, and publish stages in a build Pod), `rc-kube env propose`, and the `enva` subcommands (`enva shell`, `enva run`).',
        talks: 'Triggered through the manager by `rcctl env build`, `edit`, and `commit`. Pushes layers to an OCI registry and writes a BuildResult read by the controller.',
        links: [
          { text: 'Environments', link: '../../environments/README.md' },
        ],
      },
      {
        icon: 'i-lucide-radio-tower',
        name: 'Sandbox servers',
        code: 'datad',
        role: 'In-Pod half of datad serving E2B envd, OpenSandbox execd, SSH, and Device endpoints.',
        kind: 'package',
        path: 'internal/datad',
        does: 'Pod-side servers hosted as `rc-kube` Modules: `envdserver` (E2B `envd`), `execdserver` (OpenSandbox `execd`), `sshserver` (shell, exec, PTY, SFTP, and port forwarding), and `deviceserver` (Device lifecycle and hardware). `dataplane` configures their SPIFFE workload identity and listeners; the manager-side counterpart is the Sandbox Gateway.',
        talks: 'Accepts mTLS traffic from the Sandbox Gateway on ports `49983` (envd), `44772` (execd), and `2222` (SSH), dispatching commands through the `rc-kube` supervisor. Active only when `spec.dataPlane.enabled` is set on the Workspace.',
        links: [
          { text: 'Connect to a Workspace', link: '../../connect/README.md' },
          { text: 'E2B SDK', link: '../../connect/e2b.md' },
          { text: 'OpenSandbox SDK', link: '../../connect/opensandbox.md' },
          { text: 'SSH', link: '../../connect/ssh.md' },
        ],
      },
      {
        icon: 'i-lucide-hard-drive',
        name: 'Block filesystem',
        code: 'blockdev',
        role: 'Formats, mounts, and resizes ext4 filesystems on raw Block PVCs.',
        kind: 'package',
        path: 'pkg/blockdev',
        does: 'Provides ext4 format, mount, resize, and unmount operations for raw Block devices such as `virtio-blk` disks inside Kata microVMs. `rc-kube mount-block` (`internal/rckube/blockmount`) runs as a native sidecar that formats blank volumes, expands filesystems, and holds the mount until Pod termination.',
        talks: 'Operates on raw devices attached by kubelet and exposes the filesystem to sibling containers via mount propagation. Requires a privileged sidecar container.',
        links: [
          { text: 'How a Block volume is mounted', link: '../../operate/storage-volumes.md#how-a-block-volume-is-mounted' },
        ],
      },
      {
        icon: 'i-lucide-container',
        name: 'Docker (DinD)',
        role: 'Supervises dockerd in a sidecar, with optional lazy startup on first socket connection.',
        kind: 'package',
        path: 'internal/rckube/dockerd',
        does: 'Implements the `docker` Module inside the Docker sidecar. Verifies the resolved Docker mode, runs `dockerd`, and restarts it on exit. In lazy mode, binds the Docker socket immediately and starts `dockerd` on the first client connection.',
        talks: 'Serves Workspace processes over the Docker socket and coordinates with the `gpu-cdi` Module when a GPU is assigned to the sidecar.',
        links: [
          { text: 'Docker', link: '../../deploy/features/docker.md' },
        ],
      },
      {
        icon: 'i-lucide-cpu',
        name: 'Docker with GPU',
        role: 'Exposes Pod GPUs to nested Docker containers through CDI.',
        kind: 'package',
        path: 'internal/rckube/gpucdi',
        does: 'Implements the `gpu-cdi` Module in the Docker sidecar. Verifies NVIDIA device nodes and generates a CNCF CDI specification using `pkg/cdi/dind/nvidia`. Runs only when the Pod Manifest assigns a GPU to the sidecar.',
        talks: 'Generates the CDI specification consumed by `dockerd`.',
        links: [
          { text: 'GPUs', link: '../../deploy/features/gpu.md' },
        ],
      },
      {
        icon: 'i-lucide-memory-stick',
        name: 'LXCFS',
        role: 'Exposes container-scoped memory, CPU, uptime, and load views inside runc Workspaces.',
        kind: 'integration',
        path: 'internal/k8s/podspec/volumes_lxcfs.go',
        does: 'rc does not install LXCFS itself. When `runtime.lxcfsDir` is configured, the manager mounts LXCFS-virtualized `/proc` and `/sys` files into Linux `runc` Workspace Pods via `hostPath` volumes.',
        talks: 'Connects to the LXCFS daemon managed on each `runc` node.',
        links: [
          { text: 'LXCFS', link: '../../deploy/features/lxcfs.md' },
        ],
      },
      {
        icon: 'i-lucide-smartphone',
        name: 'x86sim',
        role: 'Drives rootless x86sim Apple simulators inside Device Pods.',
        kind: 'package',
        path: 'pkg/x86sim',
        does: 'Provides typed command builders, state and cache helpers, and a process-boundary client for the `x86sim` CLI. The `device` Module (`internal/datad/deviceserver`) uses it to boot guests and expose lifecycle and hardware endpoints.',
        talks: 'Invokes the `x86sim` binary inside the Device Pod; the manager calls the Pod\'s lifecycle service.',
        links: [
          { text: 'Device reference', link: '../../../reference/crds/devices/device.md' },
          { text: 'DeviceDefinition reference', link: '../../../reference/crds/devices/device-definition.md' },
        ],
      },
    ],
  },
  {
    id: 'client',
    title: 'Client',
    hint: 'Runs on developer workstations or CI runners; not deployed to the cluster.',
    icon: 'i-lucide-laptop',
    items: [
      {
        icon: 'i-lucide-terminal',
        name: 'rcctl',
        role: 'Command-line interface for developers, coding agents, and cluster operators.',
        kind: 'binary',
        path: 'cmd/rcctl',
        does: 'Creates and manages Workspaces, Environments, Repositories, Worktrees, Credentials, Devices, and executions. Includes `rcctl doctor` for read-only cluster diagnostics.',
        talks: 'Connects to the Kubernetes API server with your kubeconfig and reaches Workspace Pods over Pod exec via the `rc-kube` process bridge, without requiring the Sandbox Gateway.',
        links: [
          { text: 'rcctl', link: '../../cli/README.md' },
          { text: 'rcctl reference', link: '../../../reference/cli/rcctl.md' },
          { text: 'Doctor', link: '../../operate/doctor.md' },
        ],
      },
    ],
  },
  {
    id: 'libraries',
    title: 'Libraries',
    hint: 'Shared packages under `pkg/` frequently encountered by contributors.',
    icon: 'i-lucide-library',
    items: [
      {
        icon: 'i-lucide-workflow',
        name: 'reconcilex',
        role: 'Phase-table reconciliation framework powering every rc controller.',
        kind: 'package',
        path: 'pkg/k8s/reconcilex',
        does: 'Each controller declares a condition set and a phase table. Every pass reads from the cache, runs each phase\'s Observe step, executes Act only when dependencies are healthy, derives Ready, and writes status once.',
        talks: 'Built on `controller-runtime` and used by every controller under `internal/controllers`.',
        links: [
          { text: 'reconcilex README', link: 'https://github.com/nekomeowww/rc/blob/main/pkg/k8s/reconcilex/README.md' },
          { text: 'reconcilex', link: '../../../developer/tools/reconcilex.md' },
        ],
      },
      {
        icon: 'i-lucide-sliders-horizontal',
        name: 'cfval',
        role: 'Typed configuration values that track their provenance.',
        kind: 'package',
        path: 'pkg/cfval',
        does: 'Resolves values across configuration layers (default, explicit, observed) while preserving origin metadata. The `cfvalgen` code generator produces the field boilerplate.',
        talks: 'Used by manager configuration (`internal/managerconfig`) and CLI flag resolution.',
        links: [
          { text: 'cfval README', link: 'https://github.com/nekomeowww/rc/blob/main/pkg/cfval/README.md' },
          { text: 'Manager config', link: '../../../configuration/manager-config.md' },
        ],
      },
      {
        icon: 'i-lucide-tags',
        name: 'metadatagen',
        role: 'Generates label and annotation constants, catalogs, and docs from a single registry.',
        kind: 'package',
        path: 'pkg/metadatagen',
        does: 'Loads the YAML registry in `apis/metadata` and generates Go constants, metadata catalogs, and the Markdown reference page as part of `make generate`.',
        talks: 'Outputs `apis/kubernetes/metadata`, which packages across rc import.',
        links: [
          { text: 'Labels and annotations', link: '../../../reference/labels-and-annotations.md' },
        ],
      },
      {
        icon: 'i-lucide-book-text',
        name: 'refdoc',
        role: 'Generates the Reference documentation pages for this site.',
        kind: 'package',
        path: 'pkg/refdoc',
        does: 'Provides VitePress-safe Markdown helpers alongside `crddoc` (CRD schemas), `clidoc` (cobra command trees), and `helmdoc` (`values.yaml` comments), invoked by `make docs-reference`.',
        talks: 'Reads CRD schemas, the command trees of the three binaries, and the Helm chart.',
        links: [
          { text: 'Reference', link: '../../../reference/README.md' },
        ],
      },
      {
        icon: 'i-lucide-package',
        name: 'cdi/dind/nvidia',
        role: 'Zero-CGo CDI spec generator for NVIDIA GPUs inside Docker-in-Docker.',
        kind: 'package',
        path: 'pkg/cdi/dind/nvidia',
        does: 'Discovers NVIDIA device nodes, driver libraries, and HAMi vGPU files inside the Docker sidecar and writes a CNCF CDI specification (defaulting to `/etc/cdi/nvidia.yaml`) without CGo.',
        talks: 'Invoked by the `gpu-cdi` Module.',
        links: [
          { text: 'GPUs', link: '../../deploy/features/gpu.md' },
        ],
      },
    ],
  },
]

// Diagram nodes open the same details as the cards: node id -> component title.
provideMermaidDetails({
  components: componentNodeDetails({
    groups,
    labels,
    sourceBase,
    nodes: {
      rcctl: 'rcctl',
      manager: 'rc-manager',
      gateway: 'Sandbox Gateway',
      needy: 'Actor',
      jobs: 'Storage archive',
      datad: 'Sandbox servers datad',
      rckube: 'Pod supervisor rc-kube',
      enva: 'Environment builder enva',
      docker: 'Docker (DinD)',
      block: 'Block filesystem blockdev',
    },
  }),
})
</script>

# Components

`rc` consists of three binaries (`rc-manager`, `rc-kube`, and `rcctl`) together with focused Go packages spanning the control plane, user Pods, and shared libraries. For deployment and configuration details, see [Components](../../../configuration/components.md); for how resources collaborate in a typical workflow, see the [Overview](../README.md#how-the-pieces-fit).

## Where each component runs {#where-each-component-runs}

```mermaid details=components
flowchart TB
  subgraph client["Client machine"]
    rcctl["rcctl"]
    sdk["E2B / OpenSandbox SDK<br/>SSH client"]
  end
  subgraph cluster["Kubernetes cluster"]
    api["kube-apiserver"]
    manager["rc-manager<br/>(control plane)"]
    gateway["Sandbox Gateway<br/>(control plane)"]
    needy["Actor<br/>needy daemon, runner Pods"]
    jobs["Archive Jobs<br/>kopia / ext4-block"]
    subgraph pod["Workspace Pod"]
      datad["datad<br/>envd, execd, SSH"]
      rckube["rc-kube<br/>supervisor, Modules"]
      enva["enva<br/>activation"]
      docker["Docker (DinD)<br/>dockerd, gpu-cdi"]
      block["mount-block sidecar<br/>blockdev"]
    end
  end
  s3["S3 or CSI snapshots"]

  rcctl -- "Kubernetes API, Pod exec" --> api
  sdk -- "HTTPS / SSH" --> gateway
  manager -- "watch, write, Pod exec" --> api
  manager --> needy
  manager --> jobs
  jobs --> s3
  gateway -- "mTLS" --> datad
  api -. "Pod exec" .-> rckube
  datad --> rckube
  rckube --> enva
  block -- "ext4 mount" --> rckube

  class rcctl,sdk client
  class api external
  class gateway,datad gateway
  class rckube,docker workspace
  class enva env
  class block,jobs,s3 storage
```

## All components {#all-components}

Select any card below—or any node in the diagram above—to inspect its responsibilities, communication paths, and related documentation.

<ComponentGrid :groups="groups" :labels="labels" :source-base="sourceBase" />

External clients such as the <TechE2B /> and <TechOpenSandbox /> SDKs and <TechSSH /> tools are not part of `rc`; they reach <RcWorkspace>Workspaces</RcWorkspace> through the <RcSandboxGateway />. Additional shared packages under `pkg/` are cataloged in [`AGENTS.md`](../../../../../../AGENTS.md).
