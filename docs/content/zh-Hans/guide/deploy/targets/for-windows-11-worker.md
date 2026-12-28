<!-- cspell:ignore containerd cgroups kubeadm kubeconfig kubelet kubeproxy -->
<!-- cspell:ignore kubectl Flannel flanneld Geneve healthz hnsendpoint -->
<!-- cspell:ignore hostgw iface ipam ipmasq kernelspace ltsc masq nanoserver -->
<!-- cspell:ignore npipe nodename nodeport NSSM powershell proxier resolv -->
<!-- cspell:ignore systemverification VXLAN winkernel WinSW datapath -->
<!-- cspell:ignore daemonset -->

# Windows 11 节点配置

在缺少 Windows Server 节点时，可将原生 <TechWindows /> 11 主机作为实验性 worker <KubernetesNode>节点</KubernetesNode>接入混合 OS <Kubernetes /> 集群，用于开发期运行无桌面的 [Windows 11](for-windows-11-cluster.md) <RcWorkspace />（Windows 容器）。

> [!WARNING]
> 本方案仅限开发与实验。上游 Kubernetes 仅支持特定 Windows Server 版本作为 Windows worker 节点，不支持 Windows 11。切勿用于生产负载、安全边界或不可重建的数据；在共享集群中升级任何 Kubernetes、容器运行时、CNI、Windows 或网卡驱动前均须先行验证。

拓扑要点：

- **Windows 服务：** <TechContainerd />、`kubelet` 与 winkernel `kube-proxy` 以 Windows 服务运行。
- **跨 OS CNI 与路由：** Flannel（`host-gw` 后端）接管 Windows 上的 HNS L2Bridge 网络与跨 OS Pod 路由；数据包按常规三层路由转发，不启用 VXLAN 或 Geneve。
- **仅 Linux 侧 Cilium：** Cilium 仅在 <TechLinux /> 节点以链式模式挂接在 Flannel 之后，不运行于 Windows。
- **隔离污点与标签：** 通过 `os=windows:NoSchedule` 与 `cilium.io/no-schedule=true` 防止 Linux 工作负载与 Cilium 调度至 Windows 节点。

实测环境快照（不构成兼容性承诺）：Kubernetes 1.36.3、Flannel 0.28.8、Cilium 1.20.0、containerd 2.2.5、Windows 11 build 26100。

## `rc` 在该节点上支持什么 {#what-rc-supports-on-this-node}

- **Windows Workspace：** `rc` 使用 `spec.os: windows`、Windows <RcRunnerImage>runner 镜像</RcRunnerImage>及兼容存储调度 Windows <RcWorkspace />（见 [Windows 11](for-windows-11-cluster.md)）。原生运行时覆盖进程树、命名管道 IPC、ConPTY、PowerShell 生命周期动作、保留的 transcript 与通用 Electron 渲染器捕获。
- **Linux 负载与跨 OS 挂载：** <TechLinux /> Workspace 继续使用 Linux runner 镜像；<RcRepositorySync>Repository 同步</RcRepositorySync>与 <RcWorktree /> bootstrap <KubernetesJob /> 仍在 Linux 上执行。在 Windows 上挂载 <RcRepository /> 与 Worktree 需使用同时支持 Linux/Windows 挂载及 <KubernetesCSI /> <KubernetesPVC /> 克隆的 <KubernetesStorageClass />。
- **显式准入：** 保留 Windows 污点，仅向目标工作负载添加对应容忍。接入<KubernetesNode>节点</KubernetesNode>本身不会提供兼容镜像或存储驱动。

## 网络模型 {#network-model}

以下示例网段请按实际集群替换：

| 用途 | 示例 |
| --- | --- |
| <KubernetesNode>节点</KubernetesNode>底层网络 | `192.0.2.0/24` |
| <KubernetesPod /> CIDR | `10.244.0.0/16` |
| 每节点 Pod CIDR | 每节点独立 `/24` |
| <KubernetesService /> CIDR | `10.96.0.0/12` |
| 集群 DNS | `10.96.0.10` |

- **host-gw 直通要求：** 各节点 host-gw 地址之间必须无 NAT 直通（同一二层网络或底层路由可达；Wi-Fi 接入点须允许客户端互通）。
- **多网卡 Linux 节点：** Flannel 公共地址与 Cilium 直连路由网卡须位于同一可达网络，避免回程不对称导致直连 Pod 正常而跨节点 NodePort 失败。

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

## 前提条件 {#prerequisites}

操作 Windows 主机前完成以下检查：

1. 备份 etcd 与当前 CNI 配置。
2. 确认集群为每个<KubernetesNode>节点</KubernetesNode>分配唯一 <KubernetesPod /> CIDR。
3. 确认所有规划中的 host-gw 地址之间可直接互通。
4. 将 <Kubernetes /> 节点组件版本固定在集群[版本偏差策略](https://kubernetes.io/releases/version-skew-policy/)允许范围内。
5. 选用与主机 OS build 匹配的 <TechWindows /> 容器镜像（见 [Windows 容器版本兼容性](https://learn.microsoft.com/virtualization/windowscontainers/deploy-containers/version-compatibility)）。
6. 确保所有仅限 <TechLinux /> 的 DaemonSet 均声明 `kubernetes.io/os: linux`，尤其是带有通配 `Exists` 容忍的 DaemonSet。

上游参考文档（面向 Windows Server，阅读组件架构与运维说明时仍须遵循页首 Windows 11 警告）：

- [Kubernetes Windows 概览](https://kubernetes.io/docs/concepts/windows/intro/)
- [SIG Windows tools 节点指南](https://github.com/kubernetes-sigs/sig-windows-tools/blob/master/guides/guide-for-adding-windows-node.md)
- [Flannel 要求与后端](https://github.com/flannel-io/flannel/blob/master/Documentation/running.md)
- [Cilium CNI 链式模式](https://docs.cilium.io/en/stable/installation/cni-chaining/)
- [Cilium 原生路由](https://docs.cilium.io/en/stable/network/concepts/routing/)

## 准备 Linux 数据路径 {#prepare-the-linux-datapath}

若集群当前以 Cilium 作为主 CNI，须移除其跨 OS overlay 归属，在 <TechLinux /> 安装 Flannel `host-gw` 并将 Cilium 配置为链式数据路径。参考 Cilium values：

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

职责边界：

- **Flannel：** 负责创建 <KubernetesPod /> 网卡、分配 IP、维护 `host-gw` 路由及 Linux 侧 IPv4 masquerade；在 <TechWindows /> 侧下发委托 CNI 配置（下文路由出站方案将绕过通用 Windows SNAT）。
- **Cilium：** 挂接至 Linux Pod 接口，实现 Linux <KubernetesService /> 与网络策略而不新建 overlay。Cilium 不对 Windows 端点执行策略——Linux 策略仅可通过 `ipBlock` 放行可信 Windows Pod CIDR，不能按 Cilium 身份匹配。
- **Windows kube-proxy：** 原生 winkernel `kube-proxy` 负责 Windows 侧 Service 转发。

在接入工作负载前隔离 Windows 节点（下文 kubelet 首次启动时自动注册）：

```text
taint: os=windows:NoSchedule
label: cilium.io/no-schedule=true
```

确认 Cilium DaemonSet 已配置 `kubernetes.io/os: linux`。异构或多网卡 Linux <KubernetesNode>节点</KubernetesNode>需通过按节点 Cilium 配置保证其直连路由网卡与 Flannel 公共地址一致。继续前验证 Linux 侧状态：

```sh
kubectl -n kube-flannel get daemonset kube-flannel-ds
kubectl -n kube-system get daemonset cilium
kubectl -n kube-system exec daemonset/cilium -- cilium-dbg status --brief
kubectl get nodes -o wide
```

## 准备 Windows {#prepare-windows}

在管理员 PowerShell 中启用 Windows Containers 功能，按提示重启：

```powershell
Enable-WindowsOptionalFeature -Online -FeatureName Containers -All
```

从官方发布页安装版本兼容的二进制文件：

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

可将 <Kubernetes /> SIG Windows 脚本作为参考，切勿在管理员 shell 中直接执行未固定版本的远端脚本。配置 <TechContainerd /> 的 CNI 目录：

```toml
[plugins."io.containerd.grpc.v1.cri".cni]
  bin_dir = "C:\\opt\\cni\\bin"
  conf_dir = "C:\\etc\\cni\\net.d"
```

将 containerd 注册为自动启动的 `LocalSystem` 服务，并验证 CRI 命名管道：

```powershell
Get-Service containerd
Test-Path '\\.\pipe\containerd-containerd'
```

## 配置 Flannel 和 CNI {#configure-flannel-and-cni}

创建 `C:\k\flannel\net-conf.json`：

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

SNAT 基线配置 `C:\etc\cni\net.d\10-flannel.conf`（实测 <TechWindows /> 11 主机在该基线下公网 TCP 出站失败，实测可用的调整方案见 [Windows 公网出站与路由变通方案](#windows-public-egress-and-the-routed-workaround)）：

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

为 Flannel 与 `kube-proxy` 签发专用最小权限 kubeconfig（仅含 Flannel node/subnet-manager 权限与内置 `system:node-proxier` 角色），切勿将 `admin.conf` 拷贝至 Windows <KubernetesNode>节点</KubernetesNode>。存放于用户目录之外并收紧 ACL：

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

Flannel 启动命令：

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

使用 WinSW 或 NSSM 将 `flanneld`、`kubelet` 与 `kube-proxy` 封装为 Windows 服务（`LocalSystem`、自动启动、依赖 `containerd`），切勿依赖交互式 PowerShell 窗口。

## 配置 kubelet 并加入集群 {#configure-kubelet-and-join}

在 `kubelet` 服务命令中合并 kubeadm 生成的参数以及 Windows 专用与调度参数：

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

在控制平面生成短期 join token，并在 <TechWindows /> 上指定 <TechContainerd /> 管道执行加入。因 Windows 11 无法通过 kubeadm OS 检查，仅跳过 `SystemVerification`（切勿跳过全部 preflight 检查），加入完成后及时删除或等待 bootstrap token 过期：

```powershell
C:\k\kubeadm.exe join <api-address>:6443 `
  --token <short-lived-token> `
  --discovery-token-ca-cert-hash sha256:<ca-hash> `
  --cri-socket npipe:////./pipe/containerd-containerd `
  --node-name <windows-node-name> `
  --ignore-preflight-errors=SystemVerification
```

按顺序启动服务：

1. `containerd`
2. `kubelet`
3. `Flannel`
4. winkernel `kube-proxy`

等待 Flannel 创建 HNS `cbr0` L2Bridge 及根端点 `cbr0_ep` 后再启动 `kube-proxy`：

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

## 为控制平面 endpoint 地址配置路由 {#route-control-plane-endpoint-addresses}

若 API <KubernetesService /> 的 endpoint 地址位于 <TechWindows /> 底层网络不可直达的管理网段，会出现 DNS 与普通 Service 正常而 Windows <KubernetesPod /> 访问 `kubernetes.default.svc` 超时的现象。为每个 API endpoint 添加经由可达 Linux 底层地址转发的持久 `/32` 主机路由：

```powershell
New-NetRoute `
  -DestinationPrefix '<api-endpoint>/32' `
  -InterfaceAlias '<windows-underlay-interface>' `
  -NextHop '<linux-underlay-next-hop>' `
  -RouteMetric 5
```

切勿传入 `-PolicyStore PersistentStore`（`New-NetRoute` 不接受该值；省略 `PolicyStore` 时同时写入活动与持久路由表，见 [`New-NetRoute` 文档](https://learn.microsoft.com/powershell/module/nettcpip/new-netroute)）。同时验证主机与 Pod 路径：

```powershell
Get-NetRoute -AddressFamily IPv4 -PolicyStore PersistentStore
Test-NetConnection <api-endpoint> -Port 6443

kubectl exec <windows-test-pod> -- `
  curl.exe --max-time 10 -k https://kubernetes.default.svc/version
```

## Windows 公网出站与路由变通方案 {#windows-public-egress-and-the-routed-workaround}

在实测 <TechWindows /> 11 主机（build `26100.9168`）上，宿主机可正常访问公网 HTTPS，而 Windows <KubernetesPod /> 在 TCP 握手阶段超时。抓包表明出站 SNAT 与入站 SYN-ACK 均正常，但 VFP 将回包封装发往宿主机自身并以 `Unauthorized MAC` 丢弃。该现象在重建网络、独立 PCIe 交换机、重启、脱离 <Kubernetes /> 的原生容器以及无上游代理的同局域网服务器中均稳定复现，指向 NAT 回程路径故障，尚非已确认的 OS 缺陷或修复。

路由出站变通方案：

1. 在网关侧为 Windows Pod CIDR 添加持久回程路由。
2. 以 `--ip-masq=false` 运行 Flannel。
3. 在通用 NAT 例外列表中同时写入 `0.0.0.0/0` 与精确集群 Pod CIDR（实测插件仅设 `ipMasq=false` 仍会通过 `ipMasqNetwork` 生成 NAT）。
4. 保留独立的 loopback 目标策略。

已有端点须显式更新策略，或在备份数据后重建。应用该方案后，Pod 通过了直连 HTTPS、DNS、跨节点 Pod 通信与普通 ClusterIP 验证，仍存在以下已知缺口：

- 最终配置尚未经过整机重启验证。
- Pod 访问选中自身的 <KubernetesService />（hairpin）仍失败。
- 网关下一跳须保持稳定。
- 测试环境保留了应用代理配置，未验证无代理场景下的已认证应用工作流。

## 验证节点 {#verify-the-node}

检查<KubernetesNode>节点</KubernetesNode>注册状态与 Cilium 排除情况：

```sh
kubectl get node <windows-node-name> -o wide
kubectl get node <windows-node-name> --show-labels
kubectl describe node <windows-node-name>
kubectl -n kube-system get pods -l k8s-app=cilium -o wide
```

预期状态：

- 目标 <TechWindows /> 节点为 `Ready` 且 `NetworkUnavailable=False`。
- 拥有唯一 <KubernetesPod /> CIDR，Flannel public-IP 注解指向底层地址。
- 带有 `os=windows:NoSchedule` 与 `cilium.io/no-schedule=true`，且无 Cilium Pod 调度至该节点。

在每台 <TechLinux /> 节点确认存在通往 Windows Pod CIDR 的 `host-gw` 路由：

```sh
ip route show <windows-pod-cidr>
```

在 Windows 上校验 HNS 与服务状态：

```powershell
Get-HnsNetwork | Where-Object Name -eq 'cbr0'
Get-HnsEndpoint | Where-Object Name -eq 'cbr0_ep'
Get-Service containerd,kubelet,flanneld,kube-proxy-flannel
```

接纳开发工作负载前，使用临时 Linux 与 Windows Pod 逐项验证以下 9 条路径，记录结果后清理测试命名空间：

1. Linux Pod 访问 Windows Pod IP。
2. Windows Pod 访问 Linux Pod IP。
3. 双向 DNS 与 ClusterIP 访问。
4. Windows Pod 访问 `kubernetes.default.svc`。
5. 经由各 Linux 与 Windows 底层地址访问 NodePort。
6. Linux 网络策略的放行与拒绝行为。
7. 不重建工作负载的前提下重启 Flannel、kube-proxy 与 kubelet。
8. 使用 `curl.exe --noproxy '*'`、正常证书校验与连接超时访问公网 HTTP/HTTPS，并与宿主机同 URL 请求对照。
9. 单独验证 Pod 访问选中自身的 <KubernetesService />（hairpin），与访问其他 Pod 的普通 ClusterIP 区分测试。

## DaemonSet 调度审计 {#daemonset-scheduling-audit}

通配容忍会绕过 <TechWindows /> 污点。节点接入后审计全集群 DaemonSet：

```sh
kubectl get daemonsets -A -o wide
kubectl get pods -A --field-selector spec.nodeName=<windows-node-name> -o wide
```

为缺少 OS 选择器的仅限 <TechLinux /> DaemonSet 补齐 `nodeSelector`（将触发其在 Linux 节点滚动重启）：

```sh
kubectl -n <namespace> patch daemonset <name> --type merge --patch-file - <<'EOF'
spec:
  template:
    spec:
      nodeSelector:
        kubernetes.io/os: linux
EOF
```

## 重置与重试 {#reset-and-retry}

若失败实验残留无效 CNI 或 HNS 状态，先 drain 并删除 Windows <KubernetesNode>Node</KubernetesNode> 对象，备份相关目录与 HNS 清单，再停止服务并重置：

```powershell
Stop-Service kube-proxy-flannel,kubelet,flanneld,containerd
C:\k\kubeadm.exe reset --force
```

确认无负载占用实验网络后，仅删除 `cbr0`——切勿批量清理 HNS 网络，以免影响同机 Hyper-V、WSL 或 Default Switch：

```powershell
$network = Get-HnsNetwork | Where-Object Name -eq 'cbr0'
if ($network) {
  Get-HnsEndpoint |
    Where-Object VirtualNetwork -eq $network.Id |
    Remove-HnsEndpoint
  $network | Remove-HnsNetwork
}
```

将过期的 `C:\run\flannel` 子网文件与 `C:\var\lib\cni\networks\cbr0` 分配状态移至带时间戳的备份目录，切勿直接删除上层父目录。随后重启 <TechContainerd />，重新生成短期 join token 并再次加入。

## 已知限制 {#known-limitations}

- Windows 11 不在上游 <Kubernetes /> Windows 节点支持矩阵内。
- 该拓扑下 Cilium 不管理 <TechWindows /> 端点，也不对其执行网络策略。
- 依赖主 CNI 归属权或封装设备的 Cilium 特性在链式原生路由模式下可能不可用。
- Windows `host-gw` 依赖稳定的底层地址与对称路由。
- 实测 Windows 11 NAT 回程故障已通过[路由出站变通方案](#windows-public-egress-and-the-routed-workaround)绕过，但 Pod 访问自身 Service 的 hairpin 故障尚未解决。
- Windows 容器的宿主机与镜像版本兼容性约束远严于 <TechLinux />。
- 用于无人值守开发前，服务重启通过不能替代受控整机重启验证。
- Windows <RcWorkspace /> 需要专用 Windows 镜像，以及支持 Linux 与 Windows 双端挂载 <RcRepository />/<RcWorktree /> 卷的存储驱动。

## 下一步 {#next-steps}

- [Windows 11](for-windows-11-cluster.md)：在该节点运行 Workspace。
- [Windows（Virtual Kubelet）](for-windows-hyperv-cluster.md)：通过 Hyper-V 虚拟机获取完整交互式桌面。
- [支持矩阵](../support-matrix.md)：Windows Workspace 支持范围。
