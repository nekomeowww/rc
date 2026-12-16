<picture>
  <source
    width="100%"
    srcset="./docs/images/cover-dark.webp"
    media="(prefers-color-scheme: dark)"
  />
  <source
    width="100%"
    srcset="./docs/images/cover-light.webp"
    media="(prefers-color-scheme: light), (prefers-color-scheme: no-preference)"
  />
  <img width="100%" alt="rc: Persistent Kubernetes workspaces" src="./docs/images/cover-light.webp" />
</picture>

<h1 align="center">rc</h1>

`rc` runs persistent, Kubernetes-native development workspaces and agent sandboxes.

- **Git-native storage**: **Repositories** mirror Git remotes on PVCs; **Worktrees** branch off as independent CSI volume clones without re-cloning remotes.
- **Persistent Workspaces**: Long-lived Pods with persistent home directories, credentials, hot-mounted Worktrees, and `rc-kube` process supervision that survives terminal disconnects.
- **Multi-environment Workspaces (`WorkspaceEnvironment` & `EnvSpec`)**: Define reusable Home and Prefix environments declaratively with `EnvSpec` (`pixi`, `proto`, `mise`, dotfiles, system packages) or interactively with `rcctl env edit` / `commit`, mount multiple environments in one Workspace, and switch toolchains per shell with `enva` (the in-Workspace CLI symlinked next to `rc-kube`).
- **Sandbox SDK compatible (`e2b`, `opensandbox`)**: Opt-in per-Workspace HTTP/ConnectRPC/WebSocket data plane (`execd` & `envd`) behind a SPIFFE/SPIRE mTLS **Data Plane Gateway**, letting you build custom agent sandboxes without Kubernetes Pod exec.
- **Multi-OS & agent-ready**: Runs on Linux (including headless Wayland GUI + [AUV](https://github.com/moeru-ai/auv) Computer Use), Windows, and macOS, with first-class `rcctl` workflows and installable Agent Skills.

> [!NOTE]
> `rc` is under active development. Its CRDs are currently `v1alpha1` and may change between releases.

## Table of Contents

- [Start here](#start-here)
- [How it works](#how-it-works)
- [Getting started with `rcctl`](#getting-started-with-rcctl)
- [Workspace Environments](#workspace-environments)
- [Deploy](#deploy)
- [Use with sandbox SDKs (`e2b`, `opensandbox`, etc.)](#use-with-sandbox-sdks-e2b-opensandbox-etc)
- [Agent Skills](#agent-skills)
- [Platform support](#platform-support)
- [Resource model at a glance](#resource-model-at-a-glance)
- [Documentation](#documentation)
- [Contributing](#contributing)
- [License](#license)

## Start here

- **Want to launch a Workspace or manage Git mirrors from your terminal?** Start with [Getting started with `rcctl`](#getting-started-with-rcctl), [Using `rcctl`](docs/guides/connect/rcctl.md), [Workspace Environments](docs/guides/environments.md), and [Agent Skills](#agent-skills).
- **Building agent sandboxes with `e2b` or `opensandbox`?** Jump to [Use with sandbox SDKs](#use-with-sandbox-sdks-e2b-opensandbox-etc) and the [Connect guides](docs/guides/connect/README.md) ([E2B](docs/guides/connect/e2b.md) · [OpenSandbox](docs/guides/connect/opensandbox.md)).
- **Operating `rc` on a Kubernetes cluster?** Follow [Deploy](#deploy), [Composable Deployment Guides](docs/guides/deployment/README.md), [Operations](docs/guides/operations/README.md), and [Doctor](docs/doctor.md).

## How it works

<picture>
  <source
    width="100%"
    srcset="./docs/images/resource-model-dark.webp"
    media="(prefers-color-scheme: dark)"
  />
  <source
    width="100%"
    srcset="./docs/images/resource-model-light.webp"
    media="(prefers-color-scheme: light), (prefers-color-scheme: no-preference)"
  />
  <img width="100%" alt="rc resource model" src="./docs/images/resource-model-light.webp" />
</picture>

<details>
<summary>Architecture diagram (Mermaid)</summary>

```mermaid
flowchart LR
    Remote["Git Remote"] -->|mirror| Repo["Repository PVC"]
    Repo -->|CSI clone| WT["Worktree PVC"]
    WT -->|mount| WS["Workspace Pod<br/>(rc-kube supervisor)"]
    Env["WorkspaceEnvironment"] -->|home & prefix mounts| WS
    CLI["rcctl"] -->|K8s API / Pod exec| WS
    SDK["OpenSandbox execd /<br/>E2B envd SDKs"] -->|HTTPS + Token| GW["rc-data-plane-gateway"]
    GW -->|mTLS| WS
```

</details>

`rc` consists of three binaries:

- **`rc-controller`** reconciles `Repository`, `Worktree`, `WorkspaceEnvironment`, `Workspace`, `WorkspaceExec`, `WorkspaceWarmPool`, and `Credential` CRDs, and also serves the **Data Plane Gateway** (`rc-data-plane-gateway`).
- **`rc-kube`** supervises processes, transcripts, resident services, and opt-in `execd` / `envd` endpoints inside every Workspace Pod (injected automatically on Linux).
- **`rcctl`** provides the day-to-day CLI for repositories, worktrees, environments, workspaces, credentials, file copy, and process attachment.

## Getting started with `rcctl`

<picture>
  <source
    width="100%"
    srcset="./docs/images/quick-start-dark.webp"
    media="(prefers-color-scheme: dark)"
  />
  <source
    width="100%"
    srcset="./docs/images/quick-start-light.webp"
    media="(prefers-color-scheme: light), (prefers-color-scheme: no-preference)"
  />
  <img width="100%" alt="rc quick start" src="./docs/images/quick-start-light.webp" />
</picture>

Install `rcctl` via Homebrew (or see [Installation](docs/guides/installation.md#install-rcctl) for GitHub Releases and `go install`):

```sh
brew install --cask nekomeowww/rc/rcctl
```

Clone a repository mirror, branch an independent Worktree, and launch an interactive Workspace:

```sh
# 1. Mirror a repository (replace csi-hostpath-sc with your clone-capable StorageClass)
rcctl -n development repo clone https://github.com/nekomeowww/rc.git \
  --name rc --storage-class csi-hostpath-sc

# 2. Branch an independent Worktree via CSI PVC clone
rcctl -n development worktree add --repo rc --name rc-dev --branch feat/demo

# 3. Create a persistent Workspace and mount the Worktree
rcctl -n development workspace create dev \
  --image ghcr.io/nekomeowww/rc/runner:latest \
  --storage-class csi-hostpath-sc
rcctl -n development workspace mount worktree rc-dev --workspace dev --path rc

# 4. Run an interactive command (survives terminal disconnects)
rcctl -n development exec -it --cwd /workspace/rc dev -- sh
```

Day-2 commands:

```sh
rcctl -n development ps                  # List running processes across Workspaces
rcctl -n development logs <process-id>   # Stream or inspect process logs
rcctl -n development attach <process-id> # Reconnect to a running terminal
rcctl -n development cp ./file dev:/workspace/rc/file
rcctl -n development doctor              # Read-only health and storage audit
```

See [Using `rcctl`](docs/guides/connect/rcctl.md) for credentials, `repo sync`, temporary `rcctl run`, Linux Worktree hot-mounts, lifetimes, and npm caching.

## Workspace Environments

A `WorkspaceEnvironment` is a reusable, versioned setup for Workspaces described by an `EnvSpec`: either a **Home** environment (cloned into each Workspace's home volume, with optional OCI image capture for system packages) or a **Prefix** environment (mounted read-only at `/opt/rc/envs/<name>` for language toolchains such as `pixi`, `proto`, and `mise`).

Build environments from declarative `EnvSpec` files or capture an interactive shell session into a reviewable `EnvSpec`:

```sh
# 1. Build a Prefix environment from an EnvSpec file
rcctl -n development env create py --scope Prefix
rcctl -n development env build py --file py.envspec.yaml --wait

# 2. Or set up a Home environment interactively and commit the changed files
rcctl -n development env create dev --image ghcr.io/nekomeowww/rc/runner:latest
rcctl -n development env edit dev
rcctl -n development env commit dev --dry-run
rcctl -n development env commit dev

# 3. Inspect environments, revisions, and build logs
rcctl -n development env list
rcctl -n development env get py
rcctl -n development env logs py
```

A Workspace can mount one Home environment and any number of Prefix environments, pinning each environment's current revision. New shells activate the default Prefix environment automatically, and each shell can switch toolchains independently with `enva` (invocable directly as `enva` or `rc-kube enva`):

```sh
rcctl -n development workspace create polyglot \
  --env dev --env py --env node --default-env py

rcctl -n development exec -it polyglot -- bash
# Inside the Workspace shell:
enva list
enva shell node
enva run node -- npm --version
```

See [Workspace Environments](docs/guides/environments.md) for end-to-end walkthroughs, revision pinning, system package capture, and the full `EnvSpec` reference.

## Deploy

> [!IMPORTANT]
> `rc` (`v0.52.2+`) requires Kubernetes `>= 1.35` (`containerd >= 2.1` for `ImageVolume`), plus a `StorageClass` that supports **CSI volume cloning** and **`Immediate` volume binding** (not `WaitForFirstConsumer`).

### Operator (Helm, Recommended)

Deploy `rc` with the published OCI Helm chart (`oci://ghcr.io/nekomeowww/rc/charts/rc`, which manages CRDs safely by default via `crds.enabled: true` and `crds.keep: true` and includes optional community subcharts for NFD, Kata CLH, SPIRE, and CSI storage) using a composed values file (see [Composable Deployment Guides](docs/guides/deployment/README.md)) or a preset values file (`charts/rc/examples/values-kind.yaml`, `charts/rc/examples/values-baremetal-kata.yaml`, `charts/rc/examples/values-baremetal-full-stack.yaml`, or `charts/rc/examples/values-eks-production.yaml`):

```sh
helm upgrade --install rc oci://ghcr.io/nekomeowww/rc/charts/rc \
  --namespace rc-system --create-namespace \
  -f my-cluster-values.yaml
kubectl rollout status deployment/rc-controller-manager -n rc-system
```

<details>
<summary>Install without Helm (Kustomize release manifest)</summary>

```sh
kubectl apply --server-side -f https://github.com/nekomeowww/rc/releases/latest/download/install.yaml
kubectl rollout status deployment/rc-controller-manager -n rc-system
```

</details>

See [Published container images](docs/guides/installation.md#published-container-images) for the full list of controller, supervisor, helper, and runner images under `ghcr.io/nekomeowww/rc/`.

### Data Plane Gateway (optional)

`rc-data-plane-gateway` exposes `execd`, `envd`, and SSH to external orchestrators or SDKs over SPIFFE/SPIRE mTLS without Kubernetes Pod exec. It supports `PodCertificateRequest` for Kata microVMs (Kubernetes `>= 1.37`) and `csi.spiffe.io` for `runc`/`gVisor`; see [Sandbox Data Plane Gateway & SPIFFE mTLS](docs/guides/operations/sandbox-gateway.md) for deployment and Helm configuration.

Want to try `rc` locally on a disposable Kind cluster? Follow [Try locally with Kind](docs/guides/installation.md#try-locally-with-kind).

See [Installation](docs/guides/installation.md) for the compatibility matrix, Helm presets, development builds, and uninstall instructions; [Composable Deployment Guides](docs/guides/deployment/README.md) for atomic capability guides and composition rules; and [Operations & custom images](docs/guides/operations/README.md) for `rc-manager-config`, tuning, and upgrades.

## Use with sandbox SDKs (`e2b`, `opensandbox`, etc.)

Enable `spec.dataPlane.enabled: true` on a Workspace to expose both OpenSandbox `execd` and E2B `envd` wire protocols over mTLS through `rc-data-plane-gateway`. Both protocols share the same Workspace filesystem and `rc-kube` supervisor; see [Connect with E2B SDK (`envd`)](docs/guides/connect/e2b.md) and [Connect with OpenSandbox SDK (`execd`)](docs/guides/connect/opensandbox.md) for full walkthroughs.

<details>
<summary>OpenSandbox SDK (<code>execd</code>) TypeScript snippet</summary>

```ts
import { ConnectionConfig, createDefaultAdapterFactory } from '@alibaba-group/opensandbox'

const execdBaseUrl = 'https://dataplane.example.com/namespaces/development/workspaces/dev/execd'
const execd = createDefaultAdapterFactory().createExecdStack({
  connectionConfig: new ConnectionConfig({ domain: new URL(execdBaseUrl).host }),
  execdBaseUrl,
  endpointHeaders: { 'X-EXECD-ACCESS-TOKEN': process.env.WORKSPACE_ACCESS_TOKEN! },
})

await execd.files.writeFiles([
  { path: '/workspace/hello.txt', data: 'hello from opensandbox', mode: 644 },
])
```

</details>

<details>
<summary>E2B SDK (<code>envd</code>) TypeScript snippet</summary>

```ts
import { Sandbox } from 'e2b'

const sandbox = new Sandbox({
  sandboxId: 'dev',
  envdVersion: '0.11.0',
  envdAccessToken: process.env.WORKSPACE_ACCESS_TOKEN!,
  sandboxUrl: 'https://dataplane.example.com/namespaces/development/workspaces/dev/envd',
  debug: true,
})

await sandbox.files.write([
  { path: '/workspace/hello.txt', data: 'hello from e2b' },
])
const res = await sandbox.commands.run('cat /workspace/hello.txt')
```

</details>

See [Sandbox Data Plane Gateway & SPIFFE mTLS](docs/guides/operations/sandbox-gateway.md) for authentication, mTLS certificates, signed file URLs, and operator setup.

## Agent Skills

Install `rc`'s agent skills with the [Skills CLI](https://www.skills.sh/docs) and select the skills that fit your workflow:

```sh
pnpm dlx skills add nekomeowww/rc
```

With `npx`:

```sh
npx skills add nekomeowww/rc
```

Keep account mappings, private endpoints, and credential caches on the access device outside shared skills; see [local access and migration](skills/use-rc/references/local-access.md).

## Platform support

Each Workspace runs a native `rc-kube` supervisor built for its operating system. The controller and Repository jobs run on Linux.

Legend: ✅ supported · 🚧 not yet supported on this platform · ❌ not supported

| Capability | Linux | Windows | macOS |
| --- | :---: | :---: | :---: |
| Persistent Workspace home | ✅ | ✅ | ✅ |
| Interactive terminal (attach / resize) | ✅ | ✅ | ✅ |
| Process tree cleanup | ✅ | ✅ | ✅ |
| Agent and Git credentials | ✅ | ✅ | ✅ |
| Lifecycle scripts | ✅ | ✅ | ✅ |
| GPU | ✅ | ✅ | ✅ |
| GUI applications | ✅ | ✅ | ✅ |
| Computer Use ready (powered by [AUV](https://github.com/moeru-ai/auv)) | ✅ | 🚧 | ✅ |
| Repository / Worktree mounts | ✅ | ✅ | 🚧 |
| Workspace Environments | ✅ | ✅ | 🚧 |
| ConfigMap / Secret mounts | ✅ | ✅ | 🚧 |
| Port forwarding | ✅ | ✅ | 🚧 |
| Logs while suspended | ✅ | ✅ | 🚧 |
| Worktree hot-mount without restart | ✅ | ❌ | 🚧 |

See the [Windows](docs/guides/deployment/targets/for-windows-11-cluster.md), [macOS](docs/guides/deployment/targets/for-macos-cluster.md), [GUI](docs/guides/use-cases/run-gui-apps.md), and [LXCFS](docs/guides/deployment/features/lxcfs.md) guides for setup and current limits.

## Resource model at a glance

Workspaces are ordinary Kubernetes resources, so platform teams can manage them directly with controllers, GitOps, or the Kubernetes REST API.

<details>
<summary>Example <code>Workspace</code> manifest</summary>

```yaml
apiVersion: workspaces.rc.ayaka.io/v1alpha1
kind: Workspace
metadata:
  name: dev
  namespace: development
spec:
  image: ghcr.io/nekomeowww/rc/runner:latest
  idleTimeout: 1h
  maxRunDuration: 8h
  deleteAfterSuspended: 168h
  dataPlane:
    enabled: true
  environments:
    - name: dev
    - name: py
      default: true
    - name: node
  mounts:
    - name: rc
      path: rc
      worktreeRef:
        name: rc-dev
```

</details>

See [Operations & custom images](docs/guides/operations/README.md) for image upgrades, controller-injected `rc-kube`, custom Linux images, and Pod scheduling.

## Documentation

Browse the full index in [docs/README.md](docs/README.md):

- **Users**: [Installation](docs/guides/installation.md) · [Connect to Workspaces](docs/guides/connect/README.md) ([`rcctl`](docs/guides/connect/rcctl.md) · [E2B](docs/guides/connect/e2b.md) · [OpenSandbox](docs/guides/connect/opensandbox.md)) · [Workspace Environments](docs/guides/environments.md) · [Use Cases](docs/guides/use-cases/README.md) · [GUI applications](docs/guides/use-cases/run-gui-apps.md) · [Doctor](docs/doctor.md)
- **Platform engineers & SDKs**: [Connect to Workspaces](docs/guides/connect/README.md) · [Sandbox Data Plane Gateway](docs/guides/operations/sandbox-gateway.md) · [Workspace lifetimes (ADR 0007)](docs/adr/0007-workspace-lifetimes.md) · [Terms and concepts](docs/TERMS_AND_CONCEPTS.md)
- **Operators**: [Composable Deployment Guides](docs/guides/deployment/README.md) · [Operations](docs/guides/operations/README.md) ([Sandbox Gateway](docs/guides/operations/sandbox-gateway.md) · [Progressive Rollouts](docs/guides/operations/rollout.md)) · [LXCFS](docs/guides/deployment/features/lxcfs.md) · [Windows](docs/guides/deployment/targets/for-windows-11-cluster.md) · [macOS](docs/guides/deployment/targets/for-macos-cluster.md) · [Experimental Windows 11 worker](docs/guides/deployment/targets/for-windows-11-worker.md)
- **Architecture**: [ADRs (`docs/adr/`)](docs/adr/) · [Design specs (`docs/design/`)](docs/design/)

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) for the Kind development loop, test suites, generated-file rules, and pull request checklist.

## License

Licensed under the [Apache License 2.0](https://www.apache.org/licenses/LICENSE-2.0).

<picture>
  <source
    width="100%"
    srcset="./docs/images/overview-dark.webp"
    media="(prefers-color-scheme: dark)"
  />
  <source
    width="100%"
    srcset="./docs/images/overview-light.webp"
    media="(prefers-color-scheme: light), (prefers-color-scheme: no-preference)"
  />
  <img width="100%" alt="rc overview" src="./docs/images/overview-light.webp" />
</picture>
