# Runtimes & Isolation

`rc` separates the Kubernetes runtime boundary from the Workspace lifecycle so you can run a single runtime cluster-wide or mix isolation tiers on the same cluster using `RuntimeClassName` and `rollouts`.

## Choosing a Runtime

- **`runc`** *(default)*: Shared host kernel (Linux namespaces & cgroups) with `Filesystem` PVCs. Docker-in-Docker is unsafe in multi-tenant clusters (requires `allowUnsafeDefaultRuntime: true`). Best for local Kind dev, single-tenant trusted clusters, or GPU nodes without nested virtualization.
- **`gVisor`** (`gvisor`): User-space kernel (Sentry) per Pod with `Filesystem` PVCs and `kopia` (`archiveRestoreMode: job`). Docker-in-Docker is not supported. Best for multi-tenant lightweight agent sandboxes on standard non-KVM VMs (such as regular EC2 instances).
- **`Kata CLH`** (`kata-clh-runtime-rs`): Hardware-virtualized KVM microVM (Cloud Hypervisor) with raw `Block` (`virtio-blk`) PVCs, `ext4-block` archival, and Docker-in-Docker (`docker.lazy: true`). Best for multi-tenant development Workspaces needing full Linux kernel compatibility, Docker builds, or strong VM isolation on `/dev/kvm` nodes.

## Atomic Config Fragments

### 1. Kata CLH + Lazy Docker-in-Docker

Enables hardware-isolated Workspaces with raw `Block` (`virtio-blk`) home and Docker volumes, Kubernetes pod-level resource accounting, and lazy `dockerd` startup (delays starting `dockerd` until the first Docker socket access, saving boot time and idle RAM):

```yaml
managerConfig:
  config:
    runtime:
      # Accounts for runtime + dockerd sidecar at the Pod cgroup boundary (K8s >= 1.35).
      podLevelResources: true
      # Intentionally omit lxcfsDir: Kata microVMs already present guest-scoped /proc and /sys.
    docker:
      runtimeClass: kata-clh-runtime-rs
      dindImage: docker:28-dind
      storageClass: topolvm-thin
      storageVolumeMode: block
      defaultStorage: 20Gi
      lazy: true
    defaults:
      workspace:
        runtimeClassName: kata-clh-runtime-rs
        storage:
          storageClassName: topolvm-thin
          volumeMode: Block
        docker:
          enabled: true
```

Verify the `RuntimeClass` exists on your cluster before deploying:

```sh
kubectl get runtimeclass kata-clh-runtime-rs
```

### 2. Mixed `Kata CLH` + `gVisor` Cluster

When a single cluster serves both Kata KVM nodes and gVisor standard nodes, change the baseline default from Fragment 1 to `Filesystem` and route `kata-*` vs `gvisor` behaviors with `rollouts`:

```diff
     defaults:
       workspace:
-        runtimeClassName: kata-clh-runtime-rs
         storage:
           storageClassName: topolvm-thin
-          volumeMode: Block
-        docker:
-          enabled: true
+          volumeMode: Filesystem
+    rollouts:
+      homeVolumeMode:
+        default: Filesystem
+        rules:
+          - name: kata-virtio-blk
+            matchRuntimeClasses: ["kata-*"]
+            value: Block
+      dockerStorageVolumeMode:
+        default: filesystem
+        rules:
+          - name: kata-docker-block
+            matchRuntimeClasses: ["kata-*"]
+            value: block
+      features:
+        dockerLazy:
+          default: true
```

<details>
<summary>Full mixed-cluster Helm values</summary>

```yaml
managerConfig:
  config:
    runtime:
      podLevelResources: true
      # Omit lxcfsDir on Kata/gVisor-only clusters to prevent FailedMount.
    docker:
      runtimeClass: kata-clh-runtime-rs
      dindImage: docker:28-dind
      storageClass: topolvm-thin
      storageVolumeMode: block
      defaultStorage: 20Gi
      lazy: true
    defaults:
      workspace:
        storage:
          storageClassName: topolvm-thin
          volumeMode: Filesystem
    rollouts:
      homeVolumeMode:
        default: Filesystem
        rules:
          - name: kata-virtio-blk
            matchRuntimeClasses: ["kata-*"]
            value: Block
      dockerStorageVolumeMode:
        default: filesystem
        rules:
          - name: kata-docker-block
            matchRuntimeClasses: ["kata-*"]
            value: block
      features:
        dockerLazy:
          default: true
```

</details>

### 3. `runc` with LXCFS (and Mixed `runc` + Kata/gVisor)

`rc` mounts each LXCFS file using `hostPath` type `File`.

- **Kata/gVisor-only clusters**: **Omit `runtime.lxcfsDir`** completely. If `lxcfsDir` is set on nodes that do not run the LXCFS daemon, kubelet fails Pod startup with `FailedMount`.
- **`runc`-only clusters**: Install LXCFS on worker nodes (see [LXCFS guide](lxcfs.md)) and set `runtime.lxcfsDir: /var/lib/lxcfs`.
- **Mixed `runc` + Kata/gVisor clusters**: Set `runtime.lxcfsDir: /var/lib/lxcfs` and clear it for Kata and gVisor via `rollouts.lxcfsDir`:

```yaml
managerConfig:
  config:
    runtime:
      lxcfsDir: /var/lib/lxcfs
    rollouts:
      lxcfsDir:
        rules:
          - name: disable-lxcfs-on-microvm-and-sandbox
            matchRuntimeClasses: ["kata-*", "gvisor"]
            value: ""
```

On clusters with **only Kata and/or gVisor** nodes (no `runc` Workspaces), remove `lxcfsDir` cleanly:

```diff
 runtime:
   runnerImage: ghcr.io/nekomeowww/rc/runner:<version>
-  lxcfsDir: /var/lib/lxcfs
```

## Installing & Tuning `kata-deploy` (`kata-clh-runtime-rs`)

<details>
<summary>Install and tune kata-deploy on KVM nodes</summary>

On bare-metal or KVM-capable clusters, install `kata-deploy` from the official Kata Containers OCI Helm chart with the Cloud Hypervisor runtime-rs shim enabled:

```sh
helm upgrade --install kata-deploy \
  oci://ghcr.io/kata-containers/kata-deploy-charts/kata-deploy \
  --namespace kube-system \
  --set shims.clh-runtime-rs.enabled=true \
  --set shims.clh-runtime-rs.supportedArches="{amd64,arm64}" \
  --set shims.clh-runtime-rs.runtimeClass.overhead.memory=1536Mi \
  --set runtimeClasses.enabled=true \
  --set runtimeClasses.createDefault=false
```

Apply a Cloud Hypervisor configuration drop-in tuned for `rc` Workspaces (via your `kata-deploy` Helm values or `/opt/kata/share/defaults/kata-containers/config.d/99-rc-tuning.toml` on KVM nodes):

```toml
[hypervisor.clh]
# Return freed guest pages back to the host via virtio-mem / ballooning so
# post-build or idle memory does not stay pinned inside the microVM.
reclaim_guest_freed_memory = true

# Do not reserve an extra idle vCPU per microVM; rely on Pod CPU limits.
overhead_vcpus = 0

# Bypass host page cache for raw Block (virtio-blk) PVCs to prevent double
# memory caching between host and guest.
block_device_cache_direct = true

# Tune virtio-fs submount propagation, worker threads, and file handles for
# shared mounts (hot Worktrees, ImageVolume, ConfigMaps, Secrets).
# Cap thread-pool-size at 8 to bound host-side virtiofsd memory inside the Pod cgroup.
virtio_fs_extra_args = ["--announce-submounts", "--thread-pool-size=8", "--inode-file-handles=prefer"]
```

</details>

## Kata `limits.memory` Node Sizing Rule

> [!IMPORTANT]
> **Size Kata KVM nodes for `limits.memory`, not `requests.memory`.**
> Under `kata-clh-runtime-rs`, Cloud Hypervisor allocates guest VM RAM up to the Pod's **total memory `limits`** (including sidecars such as `docker:28-dind`), regardless of lower `requests.memory`.

Follow four invariants on Kata NodePools:

1. Never schedule Kata Workspaces onto instance families whose allocatable RAM is smaller than the largest Workspace class's total `limits.memory` (runtime container + `dockerd` sidecar + overhead).
2. Raise `kata-clh-runtime-rs` `RuntimeClass` `overhead.podFixed.memory` above `kata-deploy`'s `130Mi` default (recommended `1536Mi`, matching `charts/rc/values.yaml`). Host-side `virtiofsd`, `cloud-hypervisor`, `kata-shim`, KVM pagetables, and dentry/inode slab share the Pod cgroup with guest `shmem`; under `130Mi`, full guest page cache triggers host memcg OOM kills of `cloud-hypervisor` (`SandboxChanged`, exit `255`).
3. Keep `reclaim_guest_freed_memory = true` enabled in `kata-deploy` so memory freed inside the guest is returned to the host.
4. Account for concurrent active memory across co-located microVMs before raising memory overcommit ratios.

## Verification

```sh
# Kata CLH: verify guest kernel, virtio-blk device, and lazy Docker startup
rcctl -n smoke-test exec smoke-kata -- sh -c 'uname -r && lsblk && docker info --format "{{.ServerVersion}}"'

# gVisor: verify sandbox kernel and ImageVolume-injected rc-kube
rcctl -n smoke-test exec smoke-gvisor -- sh -c 'uname -a && /opt/rc/bin/rc-kube --version'
```

**Next**: Configure [Storage & S3 Archival](storage-and-archival.md) or [Sandbox Data Plane Gateway & SPIFFE mTLS](../../operations/sandbox-gateway.md).
