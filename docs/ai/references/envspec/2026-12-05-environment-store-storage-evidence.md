# Environment store storage evidence

This note measures where sealed toolchains, project environments, and caches should live, and how a Workspace should receive them. It backs the storage model in the [shared environment cache design](2026-12-05-shared-environment-cache-design.md). It compares four storage setups on two clusters:

- an NFS RWX store;
- a clone of a ZFS-backed block volume;
- an EBS snapshot clone;
- an OCI image mounted with ImageVolume.

Every strategy is compared against a cold install.

## Method

**Projects.**

| Project | Commit | Tool | Size |
| --- | --- | --- | --- |
| [honojs/hono](https://github.com/honojs/hono) | `717dc17cb80b` | pnpm 12.6.0, `virtualStoreType: global` | 1,070 lock entries |
| [prefix-dev/rattler-build](https://github.com/prefix-dev/rattler-build) | `8806a9b21864` | pixi 0.86.0, `default` environment | about 3 GB with clang, LLVM, and rust-src |
| [plausible/analytics](https://github.com/plausible/analytics) | `53c6ce3c476a` | mise 2026.12.3 | Erlang, Elixir, Node |

**Clusters.**

| | Bare-metal cluster | Managed cloud cluster |
| --- | --- | --- |
| Nodes | Two amd64 Debian 13 nodes: one writes, one reads and runs the baselines | Amazon EKS, Kubernetes 1.37, containerd 2.3.7. 2-vCPU, 8 GiB nodes; Pods requested 0.7 CPU with a 1.9 CPU limit |
| Storage | A TrueNAS ZFS appliance (lz4) serving NFSv4.1 (hard mount, 1 MiB rsize and wsize) and iSCSI (ext4 on a zvol, 16K volblocksize, `sync=standard`), plus local-path and emptyDir | gp3 EBS volumes, EBS snapshots, a managed registry, node-local XFS emptyDir |

**Store layout.** `tools/{corepack,mise}`, `cache/{pnpm,pnpm-meta,pixi,mise}`, and `envs/pixi` (pixi `detached-environments`), mounted at the same path in every Pod.

**Warm commands.**

```bash
pnpm install --frozen-lockfile --offline   # virtualStoreType: global
pixi install --locked                      # detached environment already in the store
mise install                               # MISE_DATA_DIR in the store
```

**Definitions.**

- *Attach*: time from Pod creation until the first container starts. Images were pre-pulled unless the row says otherwise.
- *TTR* (time to ready): clone bind plus attach plus install. The git clone (2–4 s) is excluded.
- Values are medians with the range in parentheses. Bare-metal readers ran 3 times, and writers once. Cloud runs used the `n` given in each row.

## Bare-metal cluster

### Time to ready (seconds)

| Project | Strategy | Bind | Attach | Install | TTR |
| --- | --- | --- | --- | --- | --- |
| pnpm | NFS, warm | 0 (shared) | 1.6 | 9.0 (5.2–10.3) | 10.5 (6.8–11.8) |
| pnpm | ZFS clone, warm | 28.0 (27.5–28.8) | 11.7 | 1.0 | 40.9 (40.7–41.2) |
| pnpm | cold, emptyDir | – | 1.5 | 14.5 (13.0–19.9) | 15.9 (14.4–21.5) |
| pnpm | cold, local-path | – | 6.4 | 18.8 (14.7–20.4) | 25.0 (21.0–26.8) |
| pixi | NFS, warm | 0 | 1.9 | 2.3 (2.1–2.7) | 4.2 (3.7–4.6) |
| pixi | ZFS clone, warm | 27.3 (25.8–36.4) | 11.2 | 2.1 | 40.5 (38.6–50.0) |
| pixi | cold, emptyDir | – | 1.4 | 25.3 (24.4–38.8) | 26.8 (25.8–40.2) |
| pixi | cold, local-path | – | 5.4 | 27.1 (24.2–34.2) | 32.4 (30.6–39.6) |
| mise | NFS, warm | 0 | 1.7 | 0.5 (0.3–0.7) | 2.3 (2.1–2.4) |
| mise | ZFS clone, warm | 26.1 (24.5–27.2) | 11.3 | 0.03 | 37.5 (37.2–37.8) |
| mise | cold, emptyDir | – | 1.6 | 8.4 (7.1–9.7) | 10.0 (8.4–11.7) |
| mise | cold, local-path | – | 5.4 | 8.7 (7.8–15.3) | 14.1 (13.2–21.8) |

**Writers (a cold populate of the store, run once):**

| Tool | NFS | iSCSI |
| --- | --- | --- |
| pnpm | 1107 s | 14 s |
| mise | 1501 s | 14 s |
| pixi | Failed twice, after 31 and 18 minutes, with stream errors while downloading into the NFS cache. A third run kept the cache on emptyDir and only the environment on NFS, and took 2669 s | 112 s |

**Other costs:**

- A snapshot became ready in 4.2 s (2.5–5.4, n=4).
- A golden iSCSI PVC bound in 22.6 s, and an NFS PVC in 2.0 s.

### Runtime and file walks (seconds, warm readers)

| Check | NFS | ZFS clone | cold emptyDir |
| --- | --- | --- | --- |
| pnpm `require('typescript')` / `pnpm exec tsc -v` | 0.71 / 0.75 | 0.57 / 0.65 | 0.62 / 0.74 |
| pnpm `find -L node_modules` (30k entries) | 5.7 | 0.17 | 0.24 |
| pixi `pixi run python -c 'import yaml,requests,boto3,zstandard'` | 2.9 (first run 41.5) | 1.8 | 2.3 |
| pixi `find` over the environment (30k entries) | 7.2 | 0.18 | 0.19 |
| mise `erl` halt / `elixir -v` | 0.83 / 0.89 | 0.65 / 0.74 | 0.54 / 0.66 |
| mise `find installs` (10.6k entries) | 3.4 | 0.08 | 0.08 |

**Footprint:**

- Warm readers wrote 0 MB to the store. pixi on NFS wrote 3 MB.
- Writers produced:
  - pnpm: 1.0 GB in 48k files;
  - pixi: 3.3 GB in 55k files, 50.5k of them multi-linked;
  - mise: 0.54 GB in 9k files.

## Managed cloud cluster

Times are in seconds. "Ready" means the Pod started and `node`, `tsc`, `elixir`, and `pixi run` all worked.

| Strategy | n | Pod start | Ready (in Pod) | Install alone | Walk / full read (5–6 GB) |
| --- | --- | --- | --- | --- | --- |
| Cold, node emptyDir (XFS) | 4 | 12–14 | 67.9 (66–75) | 57.0 (56–64): pnpm 15.7, pixi 30.9, mise 6.8 | read 115–130 |
| Cold, fresh gp3 volume | 3 | 7–12 | 67.2 (65–69) | 55.5 (53–56) | read 83 (81–90) |
| Warm, same filesystem | 7 | – | – | pnpm 1.2, pixi 4.0 (ext4) to 6.4 (XFS), mise 0.2–0.7 | – |
| Golden gp3 volume reattached | 1 | 7 | 4.3 | – | walk 9.3, read 85 |
| Volume from an EBS snapshot | 3 | 5–9 | 54.8 (53–58) | warm pnpm 8.7, pixi 43.9 (23–51) | walk 10.7, read 340 (300–508) |
| Snapshot volume, Pod started 2 / 12 / 17 min after volume creation | 3 | ~10 | 25.8 / 24.0 / 4.3 | – | read 304 / 212 / 85 |
| ImageVolume, cold node | 2 | 92–100 (pull 87–91) | 2.1–2.7 | – | read 9–33 |
| ImageVolume, image on node | 2 | 1–2 | 2.0 | – | read 9 |

**Other costs:**

- The first snapshot of the 6 GB golden volume took 390 s; incremental snapshots took 50 s. A volume from a snapshot was created in 3–18 s.
- Publishing the image took 315 s (tar 103 s, push 212 s) for a layer of 5.2 GB raw and 1.9 GB gzipped.
- EBS Fast Snapshot Restore would remove the lazy-load penalty but costs extra per hour per zone, so it was not enabled.

## Tool behaviour

- **pnpm:**
  - With the global virtual store, `node_modules` holds only symlinks into `<store>/links`, and package files are hard-linked from the content-addressed store, so nothing is copied.
  - A classic `node_modules` on a different filesystem from the store copies everything: 977 MB per checkout, 5.9–12.4 s.
  - `--offline` also needs the metadata cache (`cacheDir`) in the store; otherwise it fails with `ERR_PNPM_NO_OFFLINE_META`.
  - A read-only store fails because of the SQLite `index.db`. Copying the store to a writable directory took 4.5 s, and the install then took 2.9 s.
- **pixi:**
  - An environment hard-links from the package cache only on the same filesystem. Files that need prefix replacement (such as `bin/python`) are always copied.
  - An environment inside the checkout, built from a cache on another filesystem, copied 2.9 GB in 20.6 s.
  - On the node's XFS emptyDir, pixi did not hard-link: the apparent size was 8.5 GB, probably because of reflinks.
- **mise:**
  - mise does not hard-link.
  - A read-only `MISE_SHARED_INSTALL_DIRS` with an empty per-Pod data directory worked: a no-op install took 0.04–0.35 s with an 8 KB local footprint.
  - A read-only `MISE_DATA_DIR` fails while rebuilding shims.
- **rustup and cargo:** they need `RUSTUP_HOME` and `CARGO_HOME` under the environment prefix. Otherwise they install into the build Pod's home and the environment comes out empty.

## Findings

1. **NFS cannot be where installs write.** A populate took 18–45 minutes instead of 14–112 s, and pixi downloads failed outright. Reads of an already-warm NFS store are fast to ready (2–10 s), but file walks run 20–40x slower than local disk.
2. **A ZFS clone has a fixed cost of about 38 s** (bind about 27 s, attach and mount about 11 s) and then runs at local-disk speed. A warm pool of pre-created clones leaves only the attach on the start path.
3. **EBS snapshot clones are not worth it for Workspace start.** Ready in about 55 s is close to a cold install (67 s), and reads are 4–6x slower until the volume hydrates, 15–20 minutes later.
4. **ImageVolume is ready in about 2 s once the image is on the node.** The first pull per node and digest costs about 90 s for a 5 GB environment. It works the same on both clusters and across zones.
5. **Cold local installs take 10–67 s** for these projects. They are the floor any sharing strategy must beat, and the right path while a new artifact is still being published.

## Reproducing

- **Bare-metal:** one writer Pod per tool and store backend populates the store. Reader Pods on another node then time attach, the warm install, the runtime checks, and the file walks.
- **Cloud:**
  - Golden volume: populated once, snapshotted, then restored into fresh volumes for reader Pods started at the delays shown.
  - Image: the same tree was published as a single-layer OCI image and mounted with ImageVolume on nodes with and without the image cached.
- The raw per-run logs are not committed, because they contain environment-specific names.
