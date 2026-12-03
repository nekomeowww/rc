# EnvSpec Architecture Design

> Status: Proposed (2026-11-30)
> Migration notice (2026-12-02): the BuildKit builder described here was replaced by building in place in the device sandbox; see [In-sandbox setup capture](2026-12-02-in-sandbox-setup-capture-design.md) and [ADR-0014](../../../adr/0014-build-envspecs-with-workspace-setup-jobs.md). This note is kept as historical evidence.
> Path notice (2026-12-03): `pkg/envspec`, `pkg/envbuilder`, and `pkg/fslayer` moved to the `envbuild/` module (`envbuild/pkg/envspec`, `envbuild/pkg/builder` split into `builder`/`feature`/`registry`/`report`, `envbuild/pkg/fslayer`), and `rc-kube envbuild` became the `envbuild` binary.
> Rename notice (2026-12-03): envbuild was renamed enva on 2026-12-03 (module `enva/`, binary `enva`, image `images/enva`).
> Rename notice (2026-12-03): the EnvSpec `bake` section is now `system` (`BakeSpec` is `SystemSpec`, `BakeLayer` is `SystemLayer`), and `buildKey` hashes the `system` key.
> Related: [EnvSpec API & Schema Spec](2026-11-30-envspec-api-spec.md), [ImageVolume, Nix & BuildKit Evidence](2026-11-30-imagevolume-and-buildkit-evidence.md), [ADR-0004: Compose Workspaces from Environments and Setups](../../../adr/0004-compose-workspaces-from-environments-and-setups.md), [ADR-0010](../../../adr/0010-inject-rc-kube-from-the-controller.md), [ADR-0011](../../../adr/0011-workspace-image-upgrades.md)

## 1. Goals & Boundary

`rc` provides open, composable, declarative environment provisioning through two self-contained packages and two Kubernetes CRD extensions:

- **`pkg/envspec`** (stdlib + YAML/JSON only, zero Kubernetes or cloud SDK imports): canonical `EnvSpec` / `ResolvedEnv` IR, JSON Schema export, deterministic `buildKey` / `contentHash` hashing, `.devcontainer/devcontainer.json` compiler, and repository auto-detection heuristics.
- **`pkg/envbuilder`**: direct `moby/buildkit/client/llb` compiler supporting Dev Container Features (with `needy`-style `check_allowed` security validation and pre-fetched `llb.Local` bind-mounts), Pixi/Conda constant-prefix builds with pre-evaluated `activate.d` diffs and `JUPYTER_PATH` kernels, and `nix2container`-style layered Nix closure `ImageVolume` builds.
- **`WorkspaceLifecycleAction` extension**: per-step `name`, `workingDirectory`, `timeout`, `image`, `env` (supporting `secretKeyRef`), `secretRefs`, `configMapRefs`, and `resources` on `rc-initialize-N` initContainers (setup-only secrets never exposed to the main `runtime` container).
- **`WorkspaceSetup` CRD (ADR-0004)**: read-only OCI `ImageVolume` overlays with deterministic `PATH` ordering, fail-closed env conflict checking, and dual activation (`execve` + interactive shells).

### Strict Core Axiom
`EnvSpec` describes **strictly a single-container deterministic filesystem and process-env recipe**. Multi-container topology (`docker-compose`), PVC storage, idle lifetimes, cloud GPU SKUs, billing, multi-node RDMA/DRA scheduling, and UI metadata live **outside** `EnvSpec` in consumer wrappers (such as managed cloud control planes, GPU batch operators, or benchmark orchestrators).

---

## 2. Execution Model: Three Tiers

```mermaid
flowchart TB
    subgraph Frontends["Authoring & Detection Frontends"]
        F1["Declarative YAML / UI Form"]
        F2[".devcontainer/devcontainer.json<br/>Compiler"]
        F3["Repo Auto-Detector<br/>(pixi.toml, mise.toml, package.json, go.mod, pyproject.toml)"]
    end

    IR["Canonical EnvSpec (pkg/envspec)"]
    F1 --> IR
    F2 --> IR
    F3 --> IR

    IR -->|"User-space only<br/>(Fast Path, seconds)"| P1["/home/agent PVC<br/>rc-initialize-N or live execd"]
    IR -->|"Relocatable RO overlays<br/>(pixi, proto, weights, Nix)"| P2["WorkspaceSetup (K8s ImageVolume)<br/>~1–1.5s warm startup<br/>(--flatten on non-Linux/external targets)"]
    IR -->|"System rootfs mutations<br/>(packages, features, run, Dockerfile)"| P3["pkg/envbuilder (Rootless BuildKit LLB)<br/>-> Immutable OCI image@sha256<br/>-> Workspace.Spec.Image"]
```

### Bake vs. `ImageVolume` Decision Matrix

| Artifact / Mutation | Mechanism | Rationale |
| --- | --- | --- |
| OS packages (`apt`/`apk`/`dnf`/`pacman`), Dev Container Features (`install.sh`), `Dockerfile`, `/etc` certs | **MUST BAKE** (`Workspace.Spec.Image`) | Mutates `/usr`, `/etc`, `ld.so.cache` as `root`; `rc` runtime runs non-root (`agent:1000`, `drop ALL`). |
| Self-contained relocatable trees (`pixi`/conda-forge CUDA, `proto`, static CLIs, model weights) | **`ImageVolume` (V2)** on Linux K8s `>= 1.36`; **`COPY --from` flatten** on Windows, macOS, and external GPU clouds | Self-contained prefix trees (`RPATH`/`$ORIGIN`); zero `/usr` or `/etc` writes. |
| Nix `/nix/store` closures | **Single composed `/nix/store` `ImageVolume` (V3)** + `nix-ld` in base image | Preserves `cache.nixos.org` binary cache hits; avoids K8s duplicate `mountPath: /nix/store` rejection. |
| `mise`/`proto` user tools, dotfiles, inline files, `setup`/`maintenance` steps | **Fast Path** onto `/home/agent` PVC (`rc-initialize-N` or live `execd`) | Zero image build; survives Pod replacement. |

---

## 3. Production Invariants & Mitigations

Validated by live experiments (see [evidence](2026-11-30-imagevolume-and-buildkit-evidence.md)):

1. **Dev Container Feature OCI Media Type:** BuildKit cannot pull `application/vnd.devcontainers.layer.v1+tar` via `llb.Image()`. `pkg/envbuilder` pre-fetches feature blobs (sniffing uncompressed tar despite `.tgz` titles), validates them via `check_allowed` (blocking `privileged`, `capAdd`, `securityOpt`, `mounts`, `entrypoint`), unpacks to digest-keyed dirs, and mounts them via `llb.Local` `rw` bind-mounts (zero staging leftovers).
2. **APT Cache Mount Hygiene:** Strip `/etc/apt/apt.conf.d/docker-clean` and enable `APT::Keep-Downloaded-Packages "true"` before package or feature steps; attach persistent BuildKit cache mounts to both.
3. **Constant-Prefix Pixi/Conda + Pre-Evaluated `activate.d`:** Build Pixi/Conda `WorkspaceSetup` artifacts directly at their canonical mount path (`/opt/rc/setups/<name>`), clean dangling symlinks, evaluate `pixi shell-hook --as-is -s bash` (running all `etc/conda/activate.d/*.sh`), and embed the resulting env diff into `io.ayaka.rc.setup.v1`.
4. **Non-Clobbering Jupyter Kernel Discovery:** If `ipykernel` is present, emit `<mountPath>/share/jupyter/kernels/<name>/kernel.json` with the full activated `env` + `PATH` prepend and append `<mountPath>/share/jupyter` to `JUPYTER_PATH` (never shadowing `/usr/local/share/jupyter/kernels`).
5. **Nix `ImageVolume` `subPath` Rule:** Never mount symlink subpaths (`root/.nix-profile` fails containerd `openat` traversal). Mount only the real directory `subPath: nix/store` -> `/nix/store` (`ro`), bundle `pkgs.cacert`, and inject `/nix/store/<hash>-rc-env/bin` + `SSL_CERT_FILE` via `ActivationSpec`.
6. **Non-Root Baseline Env & Permissions:** Normalize `WorkspaceSetup` tarballs to `0:0`, `0644`/`0755` (read-only `ImageVolume`s cannot be `fsGroup`-chowned). Always inject `USER`, `LOGNAME`, writable `HOME`, `XDG_CACHE_HOME`, `PYTHONPYCACHEPREFIX`, `TRITON_CACHE_DIR`, `TORCHINDUCTOR_CACHE_DIR`, and `PIXI_CACHE_DIR`, and ensure base images ship `ca-certificates`.
7. **Three-Lane Secrets Hygiene (Unified `EnvValue{Type: "secret"}`):**
   - Build-time secrets (`Bake.Env` / `BakeLayer.Env`): BuildKit `llb.AddSecret` (`tmpfs` `/run/secrets/<key>`), never persisted in layers or `ENV`.
   - Step-scoped init secrets (`LifecycleStep.Env`): mounted exclusively on that step's `rc-initialize-N` initContainer, absent from sibling steps and the main `runtime` container.
   - Runtime secrets (`Runtime.Env`): explicit opt-in via `Workspace.Spec.Env` (`secretKeyRef`) / `CredentialRefs`.
8. **Two-Tier Build Isolation & Safe Registry GC:**
   - Tier 1 (declarative `packages`/`features`/`pixi`/`proto`): warm rootless `moby/buildkit:rootless` StatefulSet with strict `NetworkPolicy` blocking cloud metadata (`169.254.169.254`) and cluster/VPC CIDRs.
   - Tier 2 (untrusted `Dockerfile`): ephemeral per-build rootless `buildkitd` Pod destroyed on exit.
   - Registry GC must expire `cache/*` via native lifecycle rules, but only delete `envs/*` and `setups/*` after verifying zero active **or suspended** `Workspace.Status.RuntimeImage` references (preserving offline transcript reads per ADR-0011).

---

## 4. Phased Rollout

- **V1:** Land `pkg/envspec` (types, validator, JCS hashing, `.devcontainer` & repo auto-detect compilers), `WorkspaceLifecycleAction` per-step `env`/`secretRefs`/`image`/`resources`/`timeout`, `rc-kube setup apply`, and `pkg/envbuilder` emitting flattened `image@sha256` artifacts.
- **V2:** Implement ADR-0004 `WorkspaceSetup` CRD backed by Kubernetes `ImageVolume` with dual activation (`00-merged.env` + `10-hooks.sh`) and `JUPYTER_PATH` discovery, plus Tier-2 ephemeral BuildKit Pods.
- **V3:** Add `nix2container`-style layered Nix closure `ImageVolume` builder + `nix-ld` in base runner images, plus eStargz/SOCI lazy pulling for multi-GB ML/weights overlays.

---

## 5. References & Prior Art

- `rc` ADRs: [ADR-0003](../../../adr/0003-run-agent-processes-in-persistent-workspaces.md), [ADR-0004](../../../adr/0004-compose-workspaces-from-environments-and-setups.md), [ADR-0010](../../../adr/0010-inject-rc-kube-from-the-controller.md), [ADR-0011](../../../adr/0011-workspace-image-upgrades.md).
- `needy` (`https://github.com/needy-dev/needy`): `crates/devcontainer-features` (JSONC metadata, Kahn sort, `check_allowed`), `Plan` chained cache keys, `Image::Definition`.
- Dev Container Features Spec: `https://containers.dev/implementors/features/`.
- Kubernetes OCI `ImageVolume`: `https://kubernetes.io/docs/tasks/configure-pod-container/image-volumes/`.
- BuildKit & LLB: `https://github.com/moby/buildkit`.
- TensorChord `envd`: `https://envd.tensorchord.ai/`.
- Jetify Devbox (`https://www.jetify.com/devbox`), Pixi (`https://pixi.sh/`), `nix2container` (`https://github.com/nlewo/nix2container`), `nix-ld` (`https://github.com/nix-community/nix-ld`), `BaizeAI/dataset` (`https://github.com/BaizeAI/dataset`), RFC 8785 JCS (`https://datatracker.ietf.org/doc/html/rfc8785`).
