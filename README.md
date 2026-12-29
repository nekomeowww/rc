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
  <img width="100%" alt="rc — The building blocks of a software factory" src="./docs/images/cover-light.webp" />
</picture>

<p align="center">
  <a href="docs/content/en/guide/get-started/quick-start.md">Quick Start</a> ·
  <a href="docs/content/en/guide/deploy/installation.md">Deploy</a> ·
  <a href="docs/content/en/guide/connect/README.md">Connect</a> ·
  <a href="docs/content/en/guide/environments/README.md">Environments</a> ·
  <a href="docs/content/en/reference/README.md">Reference</a> ·
  <a href="CONTRIBUTING.md">Contributing</a>
</p>

`rc` is a remote computer on Kubernetes. It gives developers and coding agents persistent, scalable development environments, and also serves as an agent sandbox and RL environment — running on the Kubernetes clusters you already operate.

> [!NOTE]
> `rc` is under active development. Its CRDs are currently `v1alpha1` and may change between releases.

## Table of Contents

- [Why rc](#why-rc)
- [The building blocks](#the-building-blocks)
- [Quick start](#quick-start)
- [Connect with the tools you already use](#connect-with-the-tools-you-already-use)
- [Deploy](#deploy)
- [Platform & runtime support](#platform--runtime-support)
- [Documentation](#documentation)
- [Contributing](#contributing)
- [License](#license)

## Why rc

Running several coding agents or `git worktree` checkouts in parallel on a laptop hits a wall fast: every branch duplicates gigabytes of Git objects, `node_modules`, `target/`, `.venv`, and build artifacts until your local SSD fills up. Dependency caches and toolchains stay fragmented across checkouts and machines, and closing the laptop lid halts every running session.

If you already run a **NAS or Homelab** (ZFS, Ceph, TopoLVM, Longhorn, TrueNAS, …) or an **enterprise Kubernetes storage cluster**, `rc` turns that storage and compute into a shared, fast development fabric:

- **Stop duplicating disk space across concurrent worktrees**: Mirror each repository once into cluster storage (`Repository`), then branch independent `Worktree` volumes via CSI copy-on-write cloning — only modified blocks consume extra space, and branching takes seconds instead of re-cloning over the network.
- **Reuse toolchains and dependency caches instead of cold installs**: Build compilers, runtimes (`pixi`, `proto`, `mise`), and shared caches once in a `WorkspaceEnvironment` and mount them across every Workspace, cutting branch-to-build startup time dramatically.
- **Keep sessions alive independent of your laptop**: `rc-kube` supervises builds, dev servers, and agents inside persistent Pods so you can close your lid, switch devices, or fan out parallel agents — and automatically archive idle homes to S3 or NAS object storage.

## The building blocks

`rc` composes a handful of Kubernetes custom resources into a repeatable software factory:

| Building block | Resource / Component | What it does |
| --- | --- | --- |
| **Repository** | `Repository` | Mirrors a Git remote once into a cluster volume. Everything downstream reads from that local copy. |
| **Worktree** | `Worktree` | Clones a `Repository` volume via CSI with its own branch, reflog, and stash — no second network clone. |
| **Environment** | `WorkspaceEnvironment` | Builds compilers, runtimes (`pixi`, `proto`, `mise`), and dotfiles once into OCI layers or a reusable Home volume; shells switch toolchains with `enva`. |
| **Workspace** | `Workspace` | A persistent machine with its own home directory, credentials, hot-mounted Worktrees, and `rc-kube` process supervision that survives disconnects. Choose `runc`, `gVisor`, `Kata`, `Sysbox`, Windows, or macOS per Workspace. |
| **Features & Warm Pools** | `WorkspaceWarmPool`, `RuntimeDefinition` | Attach Docker-in-Kata, GPU (`nvproxy` / CDI), or LXCFS where supported; pre-warm Pods and archive idle homes to S3. |
| **Devices** *(experimental)* | `Device`, `DeviceDefinition` | Start auxiliary devices such as rootless iOS Simulators from a Workspace without granting Kubernetes credentials. |
| **Gateway** | `rc-data-plane-gateway` | One SPIFFE/SPIRE mTLS front door routing OpenSSH (`:2222`), E2B SDK (`:49983`), and OpenSandbox SDK (`:44772`) to Workspaces without Pod exec. |

```mermaid
flowchart LR
    Remote["Git Remote"] -->|mirror once| Repo["Repository PVC"]
    Repo -->|CSI clone| WT["Worktree PVC"]
    Env["WorkspaceEnvironment"] -->|OCI layers / Home| WS
    WT -->|mount| WS["Workspace Pod<br/>(rc-kube + enva)"]
    WS -.->|idle archive| S3["S3 Archive"]
    CLI["rcctl"] -->|Kubernetes API| WS
    Clients["SSH · E2B · OpenSandbox"] -->|mTLS| GW["Data Plane Gateway"]
    GW -->|SPIFFE mTLS| WS
```

`rc` ships three binaries (see [`cmd/README.md`](cmd/README.md)):

- **`rc-manager`** — reconciles all `rc` CRDs and serves the optional **Data Plane Gateway**.
- **`rc-kube`** — in-Pod process supervisor, resident service manager, `enva` environment switcher, and opt-in `execd` / `envd` / SSH server (injected automatically on Linux via `ImageVolume`).
- **`rcctl`** — day-to-day CLI over your existing kubeconfig for repositories, worktrees, environments, workspaces, credentials, devices, file copy, and diagnostics.

## Quick start

Install `rcctl` via Homebrew (see [Installation](docs/content/en/guide/deploy/installation.md#install-rcctl) for GitHub Releases and `go install`):

```sh
brew install --cask nekomeowww/rc/rcctl
```

Mirror a repository, branch a Worktree, and step into a persistent Workspace:

```sh
# 1. Mirror a repository once (replace csi-hostpath-sc with a clone-capable StorageClass)
rcctl -n development repo clone https://github.com/nekomeowww/rc.git \
  --name rc --storage-class csi-hostpath-sc

# 2. Branch an independent Worktree via CSI volume clone
rcctl -n development worktree add --repo rc --name rc-dev --branch feat/demo

# 3. Create a persistent Workspace and mount the Worktree
rcctl -n development workspace create dev \
  --image ghcr.io/nekomeowww/rc/runner:latest \
  --storage-class csi-hostpath-sc
rcctl -n development workspace mount worktree rc-dev --workspace dev --path rc

# 4. Run an interactive shell (processes keep running if you disconnect)
rcctl -n development exec -it --cwd /workspace/rc dev -- sh
```

Day-2 commands:

```sh
rcctl -n development ps                   # List supervised processes across Workspaces
rcctl -n development logs <process-id>    # Stream or inspect process logs
rcctl -n development attach <process-id>  # Reconnect to a running terminal
rcctl -n development cp ./file dev:/workspace/rc/file
rcctl -n development doctor               # Read-only health, storage, and blocker audit
```

<details>
<summary><strong>Reusable Workspace Environments (<code>EnvSpec</code> &amp; <code>enva</code>)</strong></summary>

Build a read-only **Prefix** toolchain from a declarative `EnvSpec`, or capture an interactive **Home** edit session into a reviewable `EnvSpec`:

```sh
# Build a Prefix environment from an EnvSpec file
rcctl -n development env create py --scope Prefix
rcctl -n development env build py --file py.envspec.yaml --wait

# Or set up a Home environment interactively and commit changed files
rcctl -n development env create dev --image ghcr.io/nekomeowww/rc/runner:latest
rcctl -n development env edit dev
rcctl -n development env commit dev --dry-run
rcctl -n development env commit dev

# Mount multiple environments in one Workspace and switch per shell with enva
rcctl -n development workspace create polyglot --env dev --env py --env node --default-env py
rcctl -n development exec -it polyglot -- bash
# Inside the Workspace:
enva list
enva shell node
enva run node -- npm --version
```

See [Workspace Environments](docs/content/en/guide/environments/README.md) for revision pinning, system package capture, and the full [`EnvSpec` reference](docs/content/en/reference/envspec.md).

</details>

## Connect with the tools you already use

| Client | Endpoint | Best for | Guide |
| --- | --- | --- | --- |
| **`rcctl`** | `kubeconfig` | Interactive terminals, repos, worktrees, environments, `cp`, `doctor` | [CLI Guide](docs/content/en/guide/cli/README.md) |
| **SSH** | `:2222` (mTLS Gateway) | Plain OpenSSH, SFTP, VS Code / Cursor / Zed Remote SSH | [SSH Guide](docs/content/en/guide/connect/ssh.md) |
| **E2B SDK** | `:49983` (`envd`) | Existing E2B agent and sandbox code pointed at `rc` | [E2B Guide](docs/content/en/guide/connect/e2b.md) |
| **OpenSandbox SDK** | `:44772` (`execd`) | OpenSandbox `execd` clients over HTTP / SSE / WebSocket | [OpenSandbox Guide](docs/content/en/guide/connect/opensandbox.md) |

Enable `spec.dataPlane.enabled: true` on a `Workspace` to expose SSH, `envd`, and `execd` over SPIFFE mTLS through `rc-data-plane-gateway` — all sharing the same filesystem and `rc-kube` supervisor.

<details>
<summary><strong>OpenSandbox SDK (<code>execd</code>) TypeScript example</strong></summary>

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
<summary><strong>E2B SDK (<code>envd</code>) TypeScript example</strong></summary>

```ts
import { Sandbox } from 'e2b'

const sandbox = new Sandbox({
  sandboxId: 'dev',
  envdVersion: '0.11.0',
  envdAccessToken: process.env.WORKSPACE_ACCESS_TOKEN!,
  sandboxUrl: 'https://dataplane.example.com/namespaces/development/workspaces/dev/envd',
})

await sandbox.files.write([
  { path: '/workspace/hello.txt', data: 'hello from e2b' },
])
const res = await sandbox.commands.run('cat /workspace/hello.txt')
```

</details>

## Deploy

> [!IMPORTANT]
> `rc` requires Kubernetes `>= 1.35` (`containerd >= 2.1` for `ImageVolume`), plus a `StorageClass` supporting **CSI volume cloning** and **`Immediate` volume binding** (not `WaitForFirstConsumer`).

Install the operator from the published OCI Helm chart (`oci://ghcr.io/nekomeowww/rc/charts/rc`). The chart manages CRDs safely (`crds.enabled: true`, `crds.keep: true`) and includes optional subcharts for NFD, Kata CLH, SPIRE, and CSI storage:

```sh
helm upgrade --install rc oci://ghcr.io/nekomeowww/rc/charts/rc \
  --namespace rc-system --create-namespace \
  -f my-cluster-values.yaml
kubectl rollout status deployment/rc-controller-manager -n rc-system
```

Ready-to-compose presets live in [`charts/rc/examples/`](charts/rc/examples/) (`values-kind.yaml`, `values-baremetal-kata.yaml`, `values-baremetal-full-stack.yaml`, `values-eks-production.yaml`).

<details>
<summary><strong>Install without Helm (Kustomize manifest)</strong></summary>

```sh
kubectl apply --server-side -f https://github.com/nekomeowww/rc/releases/latest/download/install.yaml
kubectl rollout status deployment/rc-controller-manager -n rc-system
```

</details>

Want a disposable local cluster first? Follow [Try locally with Kind](docs/content/en/guide/deploy/installation.md#try-locally-with-kind), or compose a production cluster with the [Composable Deployment Hub](docs/content/en/guide/deploy/README.md).

### Agent Skills

Install `rc`'s built-in [Agent Skills](skills/README.md) with the [Skills CLI](https://www.skills.sh/docs):

```sh
pnpm dlx skills add nekomeowww/rc
# or: npx skills add nekomeowww/rc
```

## Platform & runtime support

On Linux, Workspaces can target `runc`, `gVisor`, `Kata Containers`, or `Sysbox` per Workspace. Windows and macOS nodes run native `rc-kube` supervisors. The controller and Repository jobs run on Linux.

Legend: ✅ supported · 🚧 planned / partial · ❌ not supported

| Capability | Linux | Windows | macOS |
| --- | :---: | :---: | :---: |
| Persistent Workspace home | ✅ | ✅ | ✅ |
| Interactive terminal (attach / resize) & process tree cleanup | ✅ | ✅ | ✅ |
| Agent & Git credentials, lifecycle scripts | ✅ | ✅ | ✅ |
| GPU & GUI applications | ✅ | ✅ | ✅ |
| Computer Use ready (powered by [AUV](https://github.com/moeru-ai/auv)) | ✅ | 🚧 | ✅ |
| Repository / Worktree mounts & Workspace Environments | ✅ | ✅ | 🚧 |
| ConfigMap / Secret mounts, port forwarding, suspended logs | ✅ | ✅ | 🚧 |
| Worktree hot-mount without restart | ✅ | ❌ | 🚧 |

See the [Support Matrix](docs/content/en/guide/deploy/support-matrix.md) and [Runtime Guides](docs/content/en/guide/deploy/runtimes/README.md) for isolation trade-offs, GPU, LXCFS, Windows, and macOS limits.

<details>
<summary><strong>Example <code>Workspace</code> manifest</strong></summary>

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

## Documentation

Browse the full index in [`docs/README.md`](docs/README.md):

- **Get started & CLI**: [Quick Start](docs/content/en/guide/get-started/quick-start.md) · [Core Concepts](docs/content/en/guide/get-started/concepts.md) · [CLI](docs/content/en/guide/cli/README.md) · [Workspace Environments](docs/content/en/guide/environments/README.md) · [Use Cases](docs/content/en/use-cases/README.md)
- **Connect & SDKs**: [Connect Overview](docs/content/en/guide/connect/README.md) · [SSH](docs/content/en/guide/connect/ssh.md) · [E2B](docs/content/en/guide/connect/e2b.md) · [OpenSandbox](docs/content/en/guide/connect/opensandbox.md) · [Data Plane](docs/content/en/guide/connect/data-plane.md)
- **Deploy & operate**: [Installation](docs/content/en/guide/deploy/installation.md) · [Composable Deployment Hub](docs/content/en/guide/deploy/README.md) · [Operations](docs/content/en/guide/operate/README.md) · [Warm Pools](docs/content/en/guide/operate/warm-pools.md) · [Storage Archive](docs/content/en/guide/operate/storage-archive.md) · [Observability](docs/content/en/guide/operate/observability.md) · [Progressive Rollouts](docs/content/en/configuration/rollouts.md)
- **Reference & architecture**: [CRD Reference](docs/content/en/reference/crds/README.md) · [`rc-manager-config`](docs/content/en/configuration/manager-config.md) · [Labels & Annotations](docs/content/en/reference/labels-and-annotations.md) · [Terms & Concepts](docs/TERMS_AND_CONCEPTS.md) · [ADRs](docs/adr/) · [Design Specs](docs/design/)

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) for the Kind development loop, test suites, generated-file rules, and pull request checklist.

## License

Licensed under the [Apache License 2.0](LICENSE).
