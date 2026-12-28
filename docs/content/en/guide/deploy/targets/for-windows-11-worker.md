<!-- cspell:ignore containerd cgroups kubeadm kubeconfig kubelet kubeproxy -->
<!-- cspell:ignore kubectl Flannel flanneld Geneve healthz hnsendpoint -->
<!-- cspell:ignore hostgw iface ipam ipmasq kernelspace ltsc masq nanoserver -->
<!-- cspell:ignore npipe nodename nodeport NSSM powershell proxier resolv -->
<!-- cspell:ignore systemverification VXLAN winkernel WinSW datapath -->
<!-- cspell:ignore daemonset -->

# Windows 11 Node Setup

Attach a native <TechWindows /> 11 host to a mixed-OS <Kubernetes /> cluster as an experimental worker <KubernetesNode>node</KubernetesNode> for headless [Windows 11](for-windows-11-cluster.md) <RcWorkspace>Workspaces</RcWorkspace> (Windows containers) when no Windows Server node is available.

> [!WARNING]
> This setup is for experiments and development only. Upstream Kubernetes supports Windows worker nodes on specific Windows Server releases, not on Windows 11. Do not use it for production workloads, security boundaries, or data that you cannot recreate. Test every Kubernetes, container runtime, CNI, Windows, and network-driver update before you apply it to a shared cluster.

Architecture summary:

- **Windows services:** <TechContainerd />, `kubelet`, and winkernel `kube-proxy` run as Windows services.
- **Cross-OS CNI & routing:** Flannel (`host-gw` backend) owns the HNS L2Bridge network on Windows and cross-OS pod routing; packets travel as ordinary routed IP packets without VXLAN or Geneve.
- **Linux-only Cilium:** Cilium chains behind Flannel on <TechLinux /> nodes only and never runs on Windows.
- **Isolation taint & label:** `os=windows:NoSchedule` and `cilium.io/no-schedule=true` keep Linux workloads and Cilium off Windows nodes.

Validated snapshot (not a compatibility guarantee): Kubernetes 1.36.3, Flannel 0.28.8, Cilium 1.20.0, containerd 2.2.5, and Windows 11 build 26100.

## What `rc` supports on this node {#what-rc-supports-on-this-node}

- **Windows Workspaces:** `rc` schedules `spec.os: windows` <RcWorkspace>Workspaces</RcWorkspace> using a Windows <RcRunnerImage>runner image</RcRunnerImage> and Windows-compatible storage ([Windows 11](for-windows-11-cluster.md)). Native runtime coverage includes process trees, named-pipe IPC, ConPTY, PowerShell lifecycle actions, retained transcripts, and generic Electron renderer capture.
- **Linux workloads & cross-OS mounts:** <TechLinux /> Workspaces continue using the Linux runner image; <RcRepositorySync>Repository sync</RcRepositorySync> and <RcWorktree /> bootstrap <KubernetesJob>Jobs</KubernetesJob> still run on Linux. Mounting <RcRepository>Repositories</RcRepository> and Worktrees on Windows requires a <KubernetesStorageClass /> that supports both Linux and Windows mounts plus <KubernetesCSI /> <KubernetesPVC /> cloning.
- **Explicit admission:** Keep the Windows taint and add matching tolerations only to workloads intended for Windows. Joining a <KubernetesNode>node</KubernetesNode> does not provide a compatible image or storage driver.

## Network model {#network-model}

Replace these example ranges with your cluster values:

| Purpose | Example |
| --- | --- |
| <KubernetesNode>Node</KubernetesNode> underlay | `192.0.2.0/24` |
| <KubernetesPod /> CIDR | `10.244.0.0/16` |
| Per-node pod CIDR | one `/24` per node |
| <KubernetesService /> CIDR | `10.96.0.0/12` |
| Cluster DNS | `10.96.0.10` |

- **Direct host-gw reachability:** Every host-gw address must reach every other node without NAT (shared L2 network or infrastructure routes; Wi-Fi access points must permit client-to-client traffic).
- **Multi-homed Linux nodes:** Bind Flannel's public address and Cilium's direct-routing device to the same reachable network; asymmetric return paths can let direct pod traffic pass while breaking remote NodePort traffic.

```text
Linux pod
   |
   v
Flannel CNI -> Cilium chained endpoint -> Linux routing table
                                           |
                                ordinary routed pod packet
                                           |
                                           v
                              Windows underlay address
                                           |
                              Flannel + HNS L2Bridge
                                           |
                                       Windows pod
```

## Prerequisites {#prerequisites}

Complete these checks before modifying the Windows host:

1. Back up etcd and the current CNI configuration.
2. Confirm the cluster assigns a unique <KubernetesPod>pod</KubernetesPod> CIDR to every <KubernetesNode>node</KubernetesNode>.
3. Confirm direct reachability across all intended host-gw addresses.
4. Pin <Kubernetes /> node components within the cluster's [version-skew policy](https://kubernetes.io/releases/version-skew-policy/).
5. Choose <TechWindows /> container images compatible with the host OS build ([Windows container version compatibility](https://learn.microsoft.com/virtualization/windowscontainers/deploy-containers/version-compatibility)).
6. Ensure every <TechLinux />-only DaemonSet selects `kubernetes.io/os: linux`, especially DaemonSets carrying a catch-all `Exists` toleration.

Upstream references (written for Windows Server; consult for component layout while keeping the Windows 11 warning above in mind):

- [Kubernetes Windows overview](https://kubernetes.io/docs/concepts/windows/intro/)
- [SIG Windows tools node guide](https://github.com/kubernetes-sigs/sig-windows-tools/blob/master/guides/guide-for-adding-windows-node.md)
- [Flannel requirements and backends](https://github.com/flannel-io/flannel/blob/master/Documentation/running.md)
- [Cilium CNI chaining](https://docs.cilium.io/en/stable/installation/cni-chaining/)
- [Cilium native routing](https://docs.cilium.io/en/stable/network/concepts/routing/)

## Prepare the Linux datapath {#prepare-the-linux-datapath}

If Cilium is currently the cluster's primary CNI, replace its cross-OS overlay ownership by installing Flannel `host-gw` on <TechLinux /> and chaining Cilium behind it. Representative Cilium values:

```yaml
cni:
  chainingMode: flannel
  exclusive: false

routingMode: native
autoDirectNodeRoutes: false
ipv4NativeRoutingCIDR: 10.244.0.0/16

ipam:
  mode: delegated-plugin

enableIPv4Masquerade: false
kubeProxyReplacement: true

endpointHealthChecking:
  enabled: false

extraArgs:
  - --local-router-ipv4=169.254.23.0

k8sServiceHost: <direct-api-address>
k8sServicePort: 6443
```

Ownership boundaries:

- **Flannel:** Creates <KubernetesPod>pod</KubernetesPod> interfaces, allocates addresses, owns `host-gw` routes, and runs IPv4 masquerading on Linux. On <TechWindows />, it supplies delegated CNI config (the routed-egress workaround below bypasses general Windows SNAT).
- **Cilium:** Attaches to Linux pod interfaces for Linux <KubernetesService>Services</KubernetesService> and network policies without adding a second overlay. It does not enforce policies on Windows endpoints—Linux policies can permit a trusted Windows pod CIDR via `ipBlock`, not via Cilium workload identities.
- **Windows kube-proxy:** Native winkernel `kube-proxy` implements Services on Windows.

Exclude Windows before admitting workloads (registered by kubelet from first boot below):

```text
taint: os=windows:NoSchedule
label: cilium.io/no-schedule=true
```

Ensure the Cilium DaemonSet selects `kubernetes.io/os: linux`. On heterogeneous or multi-homed Linux <KubernetesNode>nodes</KubernetesNode>, use per-node Cilium configuration so its direct-routing interface matches Flannel's public address. Verify Linux before continuing:

```sh
kubectl -n kube-flannel get daemonset kube-flannel-ds
kubectl -n kube-system get daemonset cilium
kubectl -n kube-system exec daemonset/cilium -- cilium-dbg status --brief
kubectl get nodes -o wide
```

## Prepare Windows {#prepare-windows}

In an elevated PowerShell session, enable the Windows Containers feature and reboot if prompted:

```powershell
Enable-WindowsOptionalFeature -Online -FeatureName Containers -All
```

Install official release binaries (pinned to compatible versions):

```text
C:\Program Files\containerd\containerd.exe
C:\k\kubeadm.exe
C:\k\kubelet.exe
C:\k\flannel\kube-proxy.exe
C:\k\flannel\flanneld.exe
C:\opt\cni\bin\flannel.exe
C:\opt\cni\bin\win-bridge.exe
C:\opt\cni\bin\host-local.exe
```

Consult <Kubernetes /> SIG Windows scripts as reference rather than piping unpinned scripts into an elevated shell. Point <TechContainerd /> at the CNI directories:

```toml
[plugins."io.containerd.grpc.v1.cri".cni]
  bin_dir = "C:\\opt\\cni\\bin"
  conf_dir = "C:\\etc\\cni\\net.d"
```

Register containerd as an automatic `LocalSystem` service and verify its CRI named pipe:

```powershell
Get-Service containerd
Test-Path '\\.\pipe\containerd-containerd'
```

## Configure Flannel and CNI {#configure-flannel-and-cni}

Create `C:\k\flannel\net-conf.json`:

```json
{
  "Network": "10.244.0.0/16",
  "EnableIPv4": true,
  "EnableIPv6": false,
  "Backend": {
    "Type": "host-gw",
    "Name": "cbr0",
    "DNSServerList": "10.96.0.10"
  }
}
```

Baseline SNAT `C:\etc\cni\net.d\10-flannel.conf` (public TCP egress failed with this baseline on the tested <TechWindows /> 11 host; see [Windows public egress and the routed workaround](#windows-public-egress-and-the-routed-workaround) for the validated adjustment):

```json
{
  "name": "cbr0",
  "cniVersion": "0.3.1",
  "type": "flannel",
  "subnetFile": "C:/run/flannel/subnet.env",
  "dataDir": "C:/var/lib/cni/flannel",
  "capabilities": {
    "portMappings": true,
    "dns": true
  },
  "delegate": {
    "apiVersion": 2,
    "type": "win-bridge",
    "loopbackDSR": true,
    "policies": [
      {
        "name": "EndpointPolicy",
        "value": {
          "Type": "OutBoundNAT",
          "Settings": {
            "Exceptions": [
              "10.244.0.0/16",
              "10.96.0.0/12",
              "<node-underlay-cidr>"
            ]
          }
        }
      }
    ]
  }
}
```

Provision a dedicated, least-privilege kubeconfig for Flannel and `kube-proxy` (Flannel node/subnet-manager permissions plus `system:node-proxier`)—never copy `admin.conf` to the Windows <KubernetesNode>node</KubernetesNode>. Store it outside user profiles and lock down its ACL:

```powershell
$acl = Get-Acl C:\etc\kubernetes\network-agent.conf
$acl.SetAccessRuleProtection($true, $false)
$acl.Access | ForEach-Object { [void]$acl.RemoveAccessRule($_) }

$inheritance = [Security.AccessControl.InheritanceFlags]::None
$propagation = [Security.AccessControl.PropagationFlags]::None
$allow = [Security.AccessControl.AccessControlType]::Allow

$acl.AddAccessRule([Security.AccessControl.FileSystemAccessRule]::new(
  'SYSTEM', 'FullControl', $inheritance, $propagation, $allow))
$acl.AddAccessRule([Security.AccessControl.FileSystemAccessRule]::new(
  'BUILTIN\Administrators', 'FullControl', $inheritance, $propagation, $allow))

Set-Acl C:\etc\kubernetes\network-agent.conf $acl
```

Flannel service command:

```powershell
$env:NODE_NAME = '<windows-node-name>'

C:\k\flannel\flanneld.exe `
  --ip-masq `
  --kube-subnet-mgr `
  --kubeconfig-file=C:\etc\kubernetes\network-agent.conf `
  --iface=<windows-underlay-address> `
  --public-ip=<windows-underlay-address> `
  --net-config-path=C:\k\flannel\net-conf.json `
  --subnet-file=C:\run\flannel\subnet.env `
  --healthz-port=8081 `
  --v=4
```

Wrap `flanneld`, `kubelet`, and `kube-proxy` in a service manager (WinSW or NSSM) configured as `LocalSystem`, `Automatic`, and dependent on `containerd`—do not run them from an interactive PowerShell session.

## Configure kubelet and join {#configure-kubelet-and-join}

Combine the kubeadm-generated flags with the Windows-specific and scheduling flags for the persistent `kubelet` service:

```powershell
C:\k\kubelet.exe <kubeadm-flags> `
  --config=C:\var\lib\kubelet\config.yaml `
  --bootstrap-kubeconfig=C:\etc\kubernetes\bootstrap-kubelet.conf `
  --kubeconfig=C:\etc\kubernetes\kubelet.conf `
  --cert-dir=C:\var\lib\kubelet\pki `
  --hostname-override=<windows-node-name> `
  --node-ip=<windows-underlay-address> `
  --register-with-taints=os=windows:NoSchedule `
  --node-labels=cilium.io/no-schedule=true `
  --cgroups-per-qos=false `
  --enforce-node-allocatable="" `
  --resolv-conf=""
```

Generate a short-lived join token on the control plane and join from <TechWindows /> using the <TechContainerd /> pipe. Because Windows 11 fails kubeadm's OS check, bypass only `SystemVerification` (never all preflight checks), and delete or expire the bootstrap token once joined:

```powershell
C:\k\kubeadm.exe join <api-address>:6443 `
  --token <short-lived-token> `
  --discovery-token-ca-cert-hash sha256:<ca-hash> `
  --cri-socket npipe:////./pipe/containerd-containerd `
  --node-name <windows-node-name> `
  --ignore-preflight-errors=SystemVerification
```

Start services in order:

1. `containerd`
2. `kubelet`
3. `Flannel`
4. winkernel `kube-proxy`

Wait until Flannel creates the HNS `cbr0` L2Bridge and root `cbr0_ep` endpoint before starting `kube-proxy`:

```powershell
Import-Module HostNetworkingService
while (-not (Get-HnsNetwork | Where-Object Name -eq 'cbr0')) {
  Start-Sleep -Seconds 1
}

$env:KUBE_NETWORK = 'cbr0'

C:\k\flannel\kube-proxy.exe `
  --hostname-override=<windows-node-name> `
  --proxy-mode=kernelspace `
  --kubeconfig=C:\etc\kubernetes\network-agent.conf `
  --enable-dsr=true `
  --root-hnsendpoint-name=cbr0_ep `
  --feature-gates=WinDSR=true `
  --v=4
```

## Route control-plane endpoint addresses {#route-control-plane-endpoint-addresses}

When the API <KubernetesService /> exposes endpoint addresses on a management network unreachable from the <TechWindows /> underlay, DNS and normal Services succeed while Windows <KubernetesPod>pods</KubernetesPod> time out connecting to `kubernetes.default.svc`. Add a persistent `/32` host route per API endpoint via a reachable Linux underlay address:

```powershell
New-NetRoute `
  -DestinationPrefix '<api-endpoint>/32' `
  -InterfaceAlias '<windows-underlay-interface>' `
  -NextHop '<linux-underlay-next-hop>' `
  -RouteMetric 5
```

Do not pass `-PolicyStore PersistentStore` (`New-NetRoute` rejects it; omitting `PolicyStore` writes to both active and persistent stores—see the [`New-NetRoute` documentation](https://learn.microsoft.com/powershell/module/nettcpip/new-netroute)). Verify both host and pod paths:

```powershell
Get-NetRoute -AddressFamily IPv4 -PolicyStore PersistentStore
Test-NetConnection <api-endpoint> -Port 6443

kubectl exec <windows-test-pod> -- `
  curl.exe --max-time 10 -k https://kubernetes.default.svc/version
```

## Windows public egress and the routed workaround {#windows-public-egress-and-the-routed-workaround}

On the tested <TechWindows /> 11 host (build `26100.9168`), the host itself reached public HTTPS endpoints while Windows <KubernetesPod>pods</KubernetesPod> timed out during TCP handshakes. Packet captures showed valid outbound SNAT and incoming SYN-ACK packets, followed by VFP encapsulating the reply back toward the host and dropping it with `Unauthorized MAC`. The failure reproduced across fresh networks, a separate PCIe switch, a reboot, a standalone non-<Kubernetes /> container, and a LAN server without an upstream proxy—pointing to a broken NAT return path rather than a confirmed OS defect or fix.

Routed-egress workaround:

1. Add a persistent gateway return route for the Windows pod CIDR.
2. Run Flannel with `--ip-masq=false`.
3. Include both `0.0.0.0/0` and the exact cluster pod CIDR in the general NAT exception list (with the tested plugins, `ipMasq=false` alone still created NAT via `ipMasqNetwork`).
4. Retain the separate loopback destination policy.

Existing endpoints require an explicit policy update or recreation after saving their data. With the workaround in place, pods passed direct HTTPS, DNS, cross-node pod access, and ordinary ClusterIP access. Remaining gaps:

- Final configuration was not verified across a reboot.
- Pod-to-own-<KubernetesService /> (hairpin) traffic still fails.
- The gateway next hop must remain stable.
- Application proxy settings remained enabled, so proxy-free authenticated application workflows were not verified.

## Verify the node {#verify-the-node}

Check <KubernetesNode>node</KubernetesNode> registration and Cilium exclusion:

```sh
kubectl get node <windows-node-name> -o wide
kubectl get node <windows-node-name> --show-labels
kubectl describe node <windows-node-name>
kubectl -n kube-system get pods -l k8s-app=cilium -o wide
```

Expected state:

- The <TechWindows /> node is `Ready` with `NetworkUnavailable=False`.
- Owns a unique <KubernetesPod>pod</KubernetesPod> CIDR and advertises its underlay address in Flannel's public-IP annotation.
- Carries `os=windows:NoSchedule` and `cilium.io/no-schedule=true`, with zero Cilium pods scheduled on it.

On every <TechLinux /> node, confirm a `host-gw` route to the Windows pod CIDR:

```sh
ip route show <windows-pod-cidr>
```

On Windows, verify HNS and services:

```powershell
Get-HnsNetwork | Where-Object Name -eq 'cbr0'
Get-HnsEndpoint | Where-Object Name -eq 'cbr0_ep'
Get-Service containerd,kubelet,flanneld,kube-proxy-flannel
```

Before admitting development workloads, verify these nine paths using disposable Linux and Windows pods, then delete the test namespace:

1. Linux pod to Windows pod IP.
2. Windows pod to Linux pod IP.
3. DNS and ClusterIP in both directions.
4. Windows pod to `kubernetes.default.svc`.
5. NodePort through every Linux and Windows underlay address.
6. Linux network-policy allow and deny behavior.
7. Restarts of Flannel, kube-proxy, and kubelet without recreating workloads.
8. Public HTTP and HTTPS with `curl.exe --noproxy '*'`, standard certificate validation, and timeouts, compared against a host request to the same URL.
9. Pod-to-own-<KubernetesService /> (hairpin) separately from ordinary ClusterIP access to another pod.

## DaemonSet scheduling audit {#daemonset-scheduling-audit}

A catch-all toleration bypasses the <TechWindows /> taint. Audit DaemonSets after joining the <KubernetesNode>node</KubernetesNode>:

```sh
kubectl get daemonsets -A -o wide
kubectl get pods -A --field-selector spec.nodeName=<windows-node-name> -o wide
```

Patch any <TechLinux />-only DaemonSet missing an OS selector (expect a rolling restart on Linux nodes):

```sh
kubectl -n <namespace> patch daemonset <name> --type merge --patch-file - <<'EOF'
spec:
  template:
    spec:
      nodeSelector:
        kubernetes.io/os: linux
EOF
```

## Reset and retry {#reset-and-retry}

If an experiment leaves stale CNI or HNS state, drain and delete the Windows <KubernetesNode>Node</KubernetesNode> object first, back up relevant directories and HNS inventory, then stop services and reset:

```powershell
Stop-Service kube-proxy-flannel,kubelet,flanneld,containerd
C:\k\kubeadm.exe reset --force
```

After verifying no workload uses the experimental network, remove only `cbr0`—never bulk-delete HNS networks shared with Hyper-V, WSL, or the Default Switch:

```powershell
$network = Get-HnsNetwork | Where-Object Name -eq 'cbr0'
if ($network) {
  Get-HnsEndpoint |
    Where-Object VirtualNetwork -eq $network.Id |
    Remove-HnsEndpoint
  $network | Remove-HnsNetwork
}
```

Move stale `C:\run\flannel` subnet files and `C:\var\lib\cni\networks\cbr0` allocation state into a timestamped backup rather than deleting parent directories. Restart <TechContainerd />, generate a fresh short-lived join token, and re-join.

## Known limitations {#known-limitations}

- Windows 11 is outside the upstream <Kubernetes /> Windows-node support matrix.
- Cilium neither manages nor enforces policy on <TechWindows /> endpoints in this topology.
- Cilium features requiring primary-CNI ownership or an encapsulation device may be unavailable in chained native-routing mode.
- Windows `host-gw` requires stable underlay addressing and symmetric routes.
- The tested Windows 11 NAT return-path failure is bypassed via the [routed-egress workaround](#windows-public-egress-and-the-routed-workaround); the separate Pod-to-own-Service hairpin failure remains unresolved.
- Windows container host/image version compatibility is stricter than on <TechLinux />.
- Service restarts do not substitute for a controlled host reboot test before unattended development use.
- Windows <RcWorkspace>Workspaces</RcWorkspace> require a dedicated Windows image plus storage supporting both Linux and Windows mounts for <RcRepository />/<RcWorktree /> volumes.

## Next steps {#next-steps}

- [Windows 11](for-windows-11-cluster.md): run Workspaces on this node.
- [Windows (Virtual Kubelet)](for-windows-hyperv-cluster.md): full interactive desktop via Hyper-V VMs.
- [Support Matrix](../support-matrix.md): feature coverage for Windows Workspaces.
