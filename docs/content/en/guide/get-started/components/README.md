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
    hint: 'Runs in the manager namespace, next to the Kubernetes API server.',
    icon: 'i-lucide-server-cog',
    items: [
      {
        icon: 'i-lucide-server-cog',
        name: 'rc-manager',
        role: 'The controllers that turn rc resources into Pods, PVCs, Jobs, and Secrets.',
        kind: 'binary',
        path: 'cmd/rc-manager',
        does: 'Runs the controllers of the `configs`, `workspaces`, `repositories`, and `devices` API groups. Reads cluster-wide defaults from the `rc-manager-config` ConfigMap, with manager flags on top. It registers no admission webhooks: the CRD schemas and the controllers validate, and problems show as status conditions.',
        talks: 'The Kubernetes API server. Workspace Pods, through Pod exec and the `rc-kube` process bridge. The needy daemon, with an admin token. S3 and STS when archiving is on.',
        links: [
          { text: 'Components: rc-manager', link: '../../../configuration/components.md#rc-manager' },
          { text: 'Manager config', link: '../../../configuration/manager-config.md' },
          { text: 'rc-manager reference', link: '../../../reference/cli/rc-manager.md' },
        ],
      },
      {
        icon: 'i-lucide-shield-check',
        name: 'Sandbox Gateway',
        role: 'The public entry point for E2B, OpenSandbox, and SSH clients. Optional.',
        kind: 'package',
        path: 'internal/datad/gateway',
        does: 'Checks the Workspace access token (or a signed `/files` URL), finds the Workspace Pod, and forwards the request over mTLS. It is its own Deployment, `<release>-data-plane-gateway`, and runs the manager image as `/manager data-plane-gateway`.',
        talks: 'Clients on HTTP, SSH, or one TLS port. The Kubernetes API server, read-only. The `datad` servers in Workspace Pods, which accept only the gateway\'s SPIFFE ID.',
        links: [
          { text: 'datad prerequisites', link: '../../connect/data-plane.md' },
          { text: 'Sandbox Gateway & mTLS', link: '../../operate/security/sandbox-gateway.md' },
          { text: 'Components: Sandbox Gateway', link: '../../../configuration/components.md#data-plane-gateway' },
        ],
      },
      {
        icon: 'i-lucide-bot',
        name: 'Actor',
        role: 'Places needy on Kubernetes: one daemon per namespace and one runner Pod per Actor.',
        kind: 'package',
        path: 'internal/objects/workspaces/needy',
        does: 'needy runs a driving program, such as a coding agent, in a Firecracker VM with no network interface. rc builds the daemon, bridge, and runner Pods. The controllers are in `internal/controllers/needy`, and `pkg/needy` is rc\'s client of the daemon API. Off while `needy.image` is empty.',
        talks: 'Runners dial the daemon. The manager calls the daemon. The Actor\'s commands go to executor Workspaces.',
        links: [
          { text: 'Components: needy Actors', link: '../../../configuration/components.md#needy-actors' },
          { text: 'Actor reference', link: '../../../reference/crds/workspaces/actor.md' },
        ],
      },
      {
        icon: 'i-lucide-archive',
        name: 'Storage archive',
        role: 'Saves the home of a stopped Workspace and restores it.',
        kind: 'package',
        path: 'internal/objects/workspaces/archive',
        does: 'Plans archives in three formats: `kopia` (file-level snapshots in S3), `ext4-block` (allocated ext4 blocks, compressed, in S3), and `volume-snapshot` (CSI VolumeSnapshots). `s3archive` is the only package that links the AWS SDK.',
        talks: 'The manager creates archive and restore Jobs. The Jobs write to S3 with prefix-scoped STS credentials. `volume-snapshot` uses your CSI driver.',
        links: [
          { text: 'Storage archive', link: '../../operate/storage-archive.md' },
        ],
      },
      {
        icon: 'i-lucide-microchip',
        name: 'Resource & GPU',
        role: 'Decides how a GPU request reaches the Workspace Pod.',
        kind: 'package',
        path: 'internal/objects/workspaces/gpu.go',
        does: 'With `gpu.mode: Extended`, the Pod requests extended resources such as `nvidia.com/gpu`, for the NVIDIA device plugin or HAMi. With `DRA`, the Workspace owns a ResourceClaimTemplate (`pkg/k8s/resourceclaim`).',
        talks: 'Your GPU device plugin or DRA driver. The `gpu-cdi` Module when the Docker sidecar gets a GPU.',
        links: [
          { text: 'GPUs', link: '../../deploy/features/gpu.md' },
        ],
      },
    ],
  },
  {
    id: 'in-the-pod',
    title: 'In the Pod',
    hint: 'Runs inside each Workspace or Device Pod, in user namespaces.',
    icon: 'i-lucide-box',
    items: [
      {
        icon: 'i-lucide-gauge',
        name: 'Pod supervisor',
        code: 'rc-kube',
        role: 'The in-Pod daemon: processes, Modules, health, and lifecycle.',
        kind: 'binary',
        path: 'cmd/rc-kube',
        does: 'The entry point of every Linux Workspace Pod and Device Pod. It reads the Pod Manifest and runs the Modules of its container: the process supervisor, lifecycle actions, shell activation, edit sessions, and the health listener. In the Docker sidecar it runs the `docker` and `gpu-cdi` Modules. `rc-kube modules --probe` reports what the Pod really provides.',
        talks: 'A local control socket. The manager and `rcctl` reach it through Pod exec (`rc-kube process ...`). It comes from `runtime.rcKubeImage` as an ImageVolume, so the runner image needs no changes.',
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
        does: 'A separate Go module that imports nothing from rc. It detects toolchains in a repository, plans what to install, runs the steps, captures the changed files as OCI layers, and activates environments in shells. It runs inside `rc-kube`: `rc-kube env build` (prepare, run, publish in a build Pod), `rc-kube env propose`, and the `enva` command (`enva shell`, `enva run`).',
        talks: '`rcctl env build`, `edit`, and `commit` start it through the manager. It pushes layers to an OCI registry and writes a BuildResult that the controller reads.',
        links: [
          { text: 'Environments', link: '../../environments/README.md' },
        ],
      },
      {
        icon: 'i-lucide-radio-tower',
        name: 'Sandbox servers',
        code: 'datad',
        role: 'The in-Pod side of datad: E2B envd, OpenSandbox execd, SSH, and device servers.',
        kind: 'package',
        path: 'internal/datad',
        does: 'Pod-side servers that run as `rc-kube` Modules: `envdserver` (E2B `envd`), `execdserver` (OpenSandbox `execd`), `sshserver` (shell, exec, PTY, SFTP, port forwarding), and `deviceserver` (Device lifecycle and hardware). `dataplane` wires their SPIFFE identity and listeners. The manager-side half is the Sandbox Gateway.',
        talks: 'The gateway, over mTLS, on ports `49983` (envd), `44772` (execd), and `2222` (SSH). Commands run through the `rc-kube` supervisor. Runs only when the Workspace has `spec.dataPlane.enabled`.',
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
        role: 'Formats, mounts, and grows ext4 on raw Block PVCs.',
        kind: 'package',
        path: 'pkg/blockdev',
        does: 'ext4 format, mount, resize, and unmount helpers for raw Block devices, such as virtio-blk inside Kata microVMs. `rc-kube mount-block` (`internal/rckube/blockmount`) runs in a native sidecar: it formats a blank device, grows the filesystem, mounts it, and holds the mount until the Pod stops.',
        talks: 'kubelet attaches the raw device. The other containers see the mount through mount propagation. The sidecar is privileged.',
        links: [
          { text: 'How a Block volume is mounted', link: '../../operate/storage-volumes.md#how-a-block-volume-is-mounted' },
        ],
      },
      {
        icon: 'i-lucide-container',
        name: 'Docker (DinD)',
        role: 'Runs dockerd next to the Workspace, started on first use in lazy mode.',
        kind: 'package',
        path: 'internal/rckube/dockerd',
        does: 'The `docker` Module of the Docker sidecar. It checks that the Pod provides the decided Docker mode, runs `dockerd`, and restarts it when it exits. In lazy mode it binds the Docker socket at once and starts `dockerd` on the first client connection.',
        talks: 'Workspace processes, through the Docker socket. The `gpu-cdi` Module, when the sidecar gets a GPU.',
        links: [
          { text: 'Docker', link: '../../deploy/features/docker.md' },
        ],
      },
      {
        icon: 'i-lucide-cpu',
        name: 'Docker with GPU',
        role: 'Lets nested Docker containers use the Pod\'s GPUs.',
        kind: 'package',
        path: 'internal/rckube/gpucdi',
        does: 'The `gpu-cdi` Module of the Docker sidecar. It confirms the NVIDIA device nodes and writes a CNCF CDI spec with `pkg/cdi/dind/nvidia`. It runs only when the Pod Manifest gives the sidecar a GPU.',
        talks: '`dockerd`, which reads the CDI spec.',
        links: [
          { text: 'GPUs', link: '../../deploy/features/gpu.md' },
        ],
      },
      {
        icon: 'i-lucide-memory-stick',
        name: 'LXCFS',
        role: 'Shows a runc Workspace its own memory, CPUs, uptime, and load.',
        kind: 'integration',
        path: 'internal/k8s/podspec/volumes_lxcfs.go',
        does: 'rc does not install LXCFS. When `runtime.lxcfsDir` is set, the manager mounts the LXCFS copies of `/proc` and `/sys` files into Linux `runc` Workspace Pods with `hostPath` volumes.',
        talks: 'The LXCFS daemon that you run on each `runc` node.',
        links: [
          { text: 'LXCFS', link: '../../deploy/features/lxcfs.md' },
        ],
      },
      {
        icon: 'i-lucide-smartphone',
        name: 'x86sim',
        role: 'Drives the rootless x86sim Apple simulator in Device Pods.',
        kind: 'package',
        path: 'pkg/x86sim',
        does: 'Typed command builders, state and cache helpers, and a process-boundary client for the `x86sim` CLI. The `device` Module (`internal/datad/deviceserver`) uses it to boot the guest and serve the lifecycle and hardware services.',
        talks: 'The `x86sim` binary in the Device Pod. The manager calls the lifecycle service.',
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
    hint: 'Runs on a user or CI machine. Not deployed to the cluster.',
    icon: 'i-lucide-laptop',
    items: [
      {
        icon: 'i-lucide-terminal',
        name: 'rcctl',
        role: 'The command line tool for users, agents, and operators.',
        kind: 'binary',
        path: 'cmd/rcctl',
        does: 'Creates and manages Workspaces, Environments, Repositories, Worktrees, Credentials, Devices, and executions. `rcctl doctor` audits a cluster read-only.',
        talks: 'The Kubernetes API server, with your kubeconfig. Workspace Pods, through Pod exec and the `rc-kube` process bridge, so it needs no gateway.',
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
    hint: 'Packages under `pkg/` that contributors meet often.',
    icon: 'i-lucide-library',
    items: [
      {
        icon: 'i-lucide-workflow',
        name: 'reconcilex',
        role: 'Runs every rc controller as a table of phases.',
        kind: 'package',
        path: 'pkg/k8s/reconcilex',
        does: 'A controller declares a condition set and a phase table. Each pass reads from the cache, runs each phase\'s Observe step, runs Act only when its needs are healthy, derives Ready, and writes status once.',
        talks: 'controller-runtime. Every controller under `internal/controllers` uses it.',
        links: [
          { text: 'reconcilex README', link: 'https://github.com/nekomeowww/rc/blob/main/pkg/k8s/reconcilex/README.md' },
          { text: 'reconcilex', link: '../../../developer/tools/reconcilex.md' },
        ],
      },
      {
        icon: 'i-lucide-sliders-horizontal',
        name: 'cfval',
        role: 'Typed configuration values that keep their origin.',
        kind: 'package',
        path: 'pkg/cfval',
        does: 'Picks a value from layers (default, explicit, observed) and remembers where it came from. The `cfvalgen` generator writes the field code.',
        talks: 'The manager configuration (`internal/managerconfig`) and the manager flags.',
        links: [
          { text: 'cfval README', link: 'https://github.com/nekomeowww/rc/blob/main/pkg/cfval/README.md' },
          { text: 'Manager config', link: '../../../configuration/manager-config.md' },
        ],
      },
      {
        icon: 'i-lucide-tags',
        name: 'metadatagen',
        role: 'Generates label and annotation code and docs from one registry.',
        kind: 'package',
        path: 'pkg/metadatagen',
        does: 'Loads the YAML registry in `apis/metadata` and generates Go constants, metadata catalogs, and the Markdown reference page. Runs in `make generate`.',
        talks: '`apis/kubernetes/metadata`, which the rest of rc imports.',
        links: [
          { text: 'Labels and annotations', link: '../../../reference/labels-and-annotations.md' },
        ],
      },
      {
        icon: 'i-lucide-book-text',
        name: 'refdoc',
        role: 'Renders the Reference pages of this site.',
        kind: 'package',
        path: 'pkg/refdoc',
        does: 'Markdown helpers that are safe for VitePress, plus `crddoc` (CRD schemas), `clidoc` (cobra command trees), and `helmdoc` (`values.yaml` comments). Runs in `make docs-reference`.',
        talks: 'The CRDs, the three binaries\' commands, and the Helm chart.',
        links: [
          { text: 'Reference', link: '../../../reference/README.md' },
        ],
      },
      {
        icon: 'i-lucide-package',
        name: 'cdi/dind/nvidia',
        role: 'Generates a CDI spec for NVIDIA GPUs inside Docker-in-Docker.',
        kind: 'package',
        path: 'pkg/cdi/dind/nvidia',
        does: 'Finds NVIDIA devices, driver libraries, and HAMi vGPU files in the Docker sidecar, and writes a CNCF CDI spec (by default `/etc/cdi/nvidia.yaml`). No CGo.',
        talks: 'The `gpu-cdi` Module calls it.',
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

rc is a few programs and a set of libraries. This page names each one, says where it runs, and says what it talks to. To install and configure the deployed parts, see [Components](../../../configuration/components.md). For how the parts work together in a typical flow, see the [Overview](../README.md#how-the-pieces-fit).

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

Select a card, or a node in the diagram above, to see what the component does, what talks to it, and where to read more.

<ComponentGrid :groups="groups" :labels="labels" :source-base="sourceBase" />

E2B and <TechOpenSandbox /> SDKs and <TechSSH /> clients are not part of rc. They reach <RcWorkspace>Workspaces</RcWorkspace> through the <RcSandboxGateway />. Other packages under `pkg/` are listed in [`AGENTS.md`](../../../../../../AGENTS.md).
