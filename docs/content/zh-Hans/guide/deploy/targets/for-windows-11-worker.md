<!-- cspell:ignore containerd cgroups kubeadm kubeconfig kubelet kubeproxy -->
<!-- cspell:ignore kubectl Flannel flanneld Geneve healthz hnsendpoint -->
<!-- cspell:ignore hostgw iface ipam ipmasq kernelspace ltsc masq nanoserver -->
<!-- cspell:ignore npipe nodename nodeport NSSM powershell proxier resolv -->
<!-- cspell:ignore systemverification VXLAN winkernel WinSW datapath -->
<!-- cspell:ignore daemonset -->

# Windows 11 节点配置

本页帮助你把一台原生 <TechWindows /> 11 机器接入混合 OS 的 <Kubernetes /> 集群，作为运行 Windows <RcWorkspace /> 的实验性 worker <KubernetesNode>节点</KubernetesNode>。

仅在开发和实验时使用：当你没有 Windows Server 节点，又想在 Windows 11 机器上运行 [Windows 11](for-windows-11-cluster.md) Workspace（Windows 容器）时。

> [!WARNING]
> 这套配置仅用于实验和开发。上游 Kubernetes 支持特定 Windows Server 版本上的 Windows worker 节点，不支持 Windows 11。不要把它用于生产工作负载、安全边界或无法重建的数据。在把任何 Kubernetes、容器运行时、CNI、Windows 或网络驱动的更新应用到共享集群之前，都要先测试。

该设计使用：

- 作为 Windows 服务运行的 containerd、kubelet 和 winkernel kube-proxy；
- 由 Flannel 使用 `host-gw` 后端创建的 HNS L2Bridge 网络；
- Flannel 作为跨 OS 的通用 CNI 和路由所有者；
- 仅在 <TechLinux /> 上以链式方式接在 Flannel 之后的 Cilium；
- 一个 taint 和一个标签，让 Linux 工作负载和 Cilium 不会调度到 Windows 上。

Pod 数据包以普通路由 IP 包的形式传输。Cilium 不在 Windows 上运行，节点之间也没有 VXLAN 或 Geneve。

这套配置在 Kubernetes 1.36.3、Flannel 0.28.8、Cilium 1.20.0、containerd 2.2.5 和 Windows 11 build 26100 上测试过。这些版本只描述实验环境，不是兼容性承诺。

## `rc` 在该节点上支持什么 {#what-rc-supports-on-this-node}

`rc` 使用 `spec.os: windows`、<TechWindows /> <RcRunnerImage>runner 镜像</RcRunnerImage>以及在 Windows 上可用的存储来运行 Windows <RcWorkspace />；见 [Windows 11](for-windows-11-cluster.md)。<TechLinux /> Workspace 默认仍然使用 Linux runner 镜像。<RcRepositorySync>Repository 同步</RcRepositorySync>和 <RcWorktree /> bootstrap <KubernetesJob /> 仍然在 Linux 上运行。当 <KubernetesStorageClass /> 同时支持 Linux 和 Windows 挂载以及 <KubernetesCSI /> <KubernetesPVC /> 克隆时，Windows Workspace 可以挂载 <RcRepository /> 和 Worktree。

保留 Windows taint，并给应当运行在该节点上的工作负载添加显式的 toleration。原生运行时覆盖进程树、命名管道 IPC、ConPTY、PowerShell 生命周期动作、保留的 transcript，以及通用的 Electron 渲染器捕获。接入<KubernetesNode>节点</KubernetesNode>并不会给你兼容的镜像或存储驱动。

## 网络模型 {#network-model}

假设使用以下示例地址范围，并按你的集群替换：

| 用途 | 示例 |
| --- | --- |
| <KubernetesNode>节点</KubernetesNode>底层网络 | `192.0.2.0/24` |
| <KubernetesPod /> CIDR | `10.244.0.0/16` |
| 每节点 Pod CIDR | 每个节点一个 `/24` |
| <KubernetesService /> CIDR | `10.96.0.0/12` |
| 集群 DNS | `10.96.0.10` |

每个 host-gw 地址都必须能在不经 NAT 的情况下被其他所有节点访问。它们可以共享一个二层网络，也可以使用基础设施路由。使用 Wi-Fi 时，接入点还必须允许客户端之间的流量。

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

在多网卡的 <TechLinux /> 节点上，Flannel 公共地址和 Cilium 直接路由设备必须使用同一个可达网络。不对称的回程路径可能导致直接的 Pod 流量正常，而远程 NodePort 流量失败。

## 前提条件 {#prerequisites}

在改动 Windows 主机之前：

1. 备份 etcd 和当前的 CNI 配置。
2. 确认集群给每个<KubernetesNode>节点</KubernetesNode>分配了唯一的 <KubernetesPod /> CIDR。
3. 确认所有计划使用的 host-gw 地址之间可以直接互通。
4. 把 <Kubernetes /> 节点组件固定到集群[版本偏差策略](https://kubernetes.io/releases/version-skew-policy/)允许的版本。
5. 选择与主机 build 兼容的 <TechWindows /> 容器镜像。见 [Windows 容器版本兼容性](https://learn.microsoft.com/virtualization/windowscontainers/deploy-containers/version-compatibility)。
6. 让每个仅限 <TechLinux /> 的 DaemonSet 都选择 `kubernetes.io/os: linux`，尤其是带有通配 `Exists` toleration 的 DaemonSet。

上游参考资料假设使用 Windows Server。阅读它们以了解组件布局和运维背景，但请牢记本页顶部的警告：

- [Kubernetes Windows 概览](https://kubernetes.io/docs/concepts/windows/intro/)
- [SIG Windows tools 节点指南](https://github.com/kubernetes-sigs/sig-windows-tools/blob/master/guides/guide-for-adding-windows-node.md)
- [Flannel 要求与后端](https://github.com/flannel-io/flannel/blob/master/Documentation/running.md)
- [Cilium CNI 链式模式](https://docs.cilium.io/en/stable/installation/cni-chaining/)
- [Cilium 原生路由](https://docs.cilium.io/en/stable/network/concepts/routing/)

## 准备 Linux 数据路径 {#prepare-the-linux-datapath}

如果集群已经把 Cilium 用作主 CNI，它就不能继续作为跨 OS overlay 的所有者。在 <TechLinux /> 上安装 Flannel host-gw，然后把 Cilium 配置为链式的 Linux 数据路径。

一个典型的 Cilium values 片段：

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

职责边界很重要：

- Flannel 创建 <KubernetesPod /> 网络接口、分配地址、管理 host-gw 路由，并在 Linux 上执行 IPv4 masquerade。在 <TechWindows /> 上，它提供委托的 CNI 配置；下文的路由出站变通方案绕过了通用的 Windows SNAT。
- Cilium 挂接到 Linux Pod 网络接口上，实现 Linux <KubernetesService /> 和 Linux 网络策略，不会创建第二层 overlay。
- 原生的 Windows kube-proxy 在 Windows 上实现 Service。
- Cilium 策略不对 Windows endpoint 生效。Linux 策略可以用 `ipBlock` 放行受信任的 Windows Pod CIDR，但无法选择由 Cilium 管理的 Windows 工作负载身份。

在接纳工作负载之前先排除 Windows。本页后面的 kubelet 配置会从首次启动起就注册以下两项：

```text
taint: os=windows:NoSchedule
label: cilium.io/no-schedule=true
```

确保 Cilium DaemonSet 也带有 `kubernetes.io/os: linux`。在异构或多网卡的 Linux <KubernetesNode>节点</KubernetesNode>上，使用按节点的 Cilium 配置，选择拥有 Flannel 公共地址的同一个直接路由网络接口。

继续之前先验证 Linux：

```sh
kubectl -n kube-flannel get daemonset kube-flannel-ds
kubectl -n kube-system get daemonset cilium
kubectl -n kube-system exec daemonset/cilium -- cilium-dbg status --brief
kubectl get nodes -o wide
```

## 准备 Windows {#prepare-windows}

在提升权限的 PowerShell 会话中运行准备命令。启用 Windows Containers 功能，如果 Windows 要求，则重启：

```powershell
Enable-WindowsOptionalFeature -Online -FeatureName Containers -All
```

从官方发布页安装以下文件，并固定兼容的版本：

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

把 <Kubernetes /> SIG Windows 的准备脚本当作参考，不要把未固定版本的脚本直接下载到管理员 shell 中运行。把 containerd 的 CNI 目录配置为：

```toml
[plugins."io.containerd.grpc.v1.cri".cni]
  bin_dir = "C:\\opt\\cni\\bin"
  conf_dir = "C:\\etc\\cni\\net.d"
```

把 <TechContainerd /> 安装为自动启动的 LocalSystem 服务，并在继续之前验证它的 CRI 命名管道：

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

下面的 `C:\etc\cni\net.d\10-flannel.conf` 是 SNAT 基线配置。在测试用的 <TechWindows /> 11 主机上，使用该配置时公网 TCP 出站失败；经过验证的部署调整见 [Windows 公网出站与路由变通方案](#windows-public-egress-and-the-routed-workaround)。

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

为主机上的 Flannel 和 kube-proxy 服务创建一个专用的最小权限 kubeconfig。不要把 `admin.conf` 复制到 Windows <KubernetesNode>节点</KubernetesNode>上。该身份需要 Flannel 的 node/subnet-manager 权限以及内置的 `system:node-proxier` 角色。把 kubeconfig 存放在用户配置文件目录之外，并限制它的 ACL：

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

使用 Windows 节点名和它可路由的底层网络地址运行 Flannel：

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

用 WinSW 或 NSSM 之类的服务包装器安装这条命令。把服务配置为 LocalSystem、自动启动，并依赖 containerd。kubelet 和 kube-proxy 也照此处理；不要依赖交互式 PowerShell 窗口。

## 配置 kubelet 并加入集群 {#configure-kubelet-and-join}

持久运行的 kubelet 命令需要 kubeadm 生成的参数，以及以下 Windows 专用和调度相关的设置：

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

在控制平面上生成一个短期有效的 join 命令。在 <TechWindows /> 上加上 <TechContainerd /> 管道和<KubernetesNode>节点</KubernetesNode>名。Windows 11 无法通过 kubeadm 的受支持 OS 检查，因此这套实验配置只跳过 `SystemVerification`：

```powershell
C:\k\kubeadm.exe join <api-address>:6443 `
  --token <short-lived-token> `
  --discovery-token-ca-cert-hash sha256:<ca-hash> `
  --cri-socket npipe:////./pipe/containerd-containerd `
  --node-name <windows-node-name> `
  --ignore-preflight-errors=SystemVerification
```

不要跳过所有 preflight 错误。join 成功后，删除 bootstrap token 或让它过期。

按以下顺序启动服务：

1. containerd
2. kubelet
3. Flannel
4. winkernel kube-proxy

Flannel 会创建 HNS `cbr0` L2Bridge 和根 endpoint `cbr0_ep`。只有在该网络存在之后才运行 kube-proxy：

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

API 的 <Kubernetes /> <KubernetesService /> 可能会选中位于管理网络上的 endpoint 地址，而 <TechWindows /> 底层网络无法直接访问该网络。这种情况下，DNS 和普通 Service 可以正常工作，但 Windows <KubernetesPod /> 对 `kubernetes.default.svc` 的请求会超时。

为每个 API endpoint 添加一条持久的 `/32` 主机路由，经由一个可达的 Linux 底层网络地址转发：

```powershell
New-NetRoute `
  -DestinationPrefix '<api-endpoint>/32' `
  -InterfaceAlias '<windows-underlay-interface>' `
  -NextHop '<linux-underlay-next-hop>' `
  -RouteMetric 5
```

不要传入 `-PolicyStore PersistentStore`；`New-NetRoute` 不接受这个值。不带 `PolicyStore` 参数时，Windows 会同时在活动存储和持久存储中创建路由。同时验证主机路径和 Pod 路径：

```powershell
Get-NetRoute -AddressFamily IPv4 -PolicyStore PersistentStore
Test-NetConnection <api-endpoint> -Port 6443

kubectl exec <windows-test-pod> -- `
  curl.exe --max-time 10 -k https://kubernetes.default.svc/version
```

参数的当前行为见 [`New-NetRoute` 文档](https://learn.microsoft.com/powershell/module/nettcpip/new-netroute)。

## Windows 公网出站与路由变通方案 {#windows-public-egress-and-the-routed-workaround}

在测试用的 <TechWindows /> 11 主机（build `26100.9168`）上，主机本身可以访问公网 HTTPS endpoint，但普通 Windows <KubernetesPod /> 在建立 TCP 连接时超时。抓包显示出站 SNAT 正确，有效的 SYN-ACK 也到达了 Windows。随后 VFP 把回包封装后发往主机自身，并以 `Unauthorized MAC` 丢弃。全新的网络、单独的 PCIe 交换机、重启，以及不经 <Kubernetes /> 的原生容器，都出现了相同的故障。同一局域网上的一台服务器在没有上游代理路径的情况下也出现了该故障。这说明问题出在 NAT 回程路径上，而不是一个已确认的 OS 缺陷或修复。

变通方案是路由出站：

1. 为 Windows Pod CIDR 添加一条持久的网关回程路由。
2. 以 `--ip-masq=false` 运行 Flannel。
3. 把 `0.0.0.0/0` 和确切的集群 Pod CIDR 都放进通用 NAT 例外列表。在测试用的插件中，仅设置 `ipMasq=false` 仍会通过 `ipMasqNetwork` 创建 NAT。
4. 保留单独的 loopback 目标策略。

现有 endpoint 需要显式更新策略，或者在保存数据后重建。

使用该变通方案后，Pod 通过了直接 HTTPS、DNS、跨节点 Pod 访问和普通 ClusterIP 访问测试。仍有已知的缺口：

- 最终配置没有经过重启测试。
- Pod 调用选中自身的 <KubernetesService />（hairpin）仍然失败。
- 网关下一跳必须保持稳定。
- 应用的代理设置保留未动，因此没有测试不经代理的已认证应用工作流。

## 验证节点 {#verify-the-node}

检查注册和排除情况：

```sh
kubectl get node <windows-node-name> -o wide
kubectl get node <windows-node-name> --show-labels
kubectl describe node <windows-node-name>
kubectl -n kube-system get pods -l k8s-app=cilium -o wide
```

预期状态：

- Windows <KubernetesNode>节点</KubernetesNode>处于 Ready；
- 它拥有一个唯一的 <KubernetesPod /> CIDR；
- `NetworkUnavailable` 为 false；
- 它的 Flannel public-IP 注解包含底层网络地址；
- 它带有 `os=windows:NoSchedule` 和 `cilium.io/no-schedule=true`；并且
- 没有 Cilium Pod 运行在它上面。

在每个 <TechLinux /> 节点上，验证存在通往 Windows Pod CIDR 的 host-gw 路由：

```sh
ip route show <windows-pod-cidr>
```

在 Windows 上，验证 HNS 和服务：

```powershell
Get-HnsNetwork | Where-Object Name -eq 'cbr0'
Get-HnsEndpoint | Where-Object Name -eq 'cbr0_ep'
Get-Service containerd,kubelet,flanneld,kube-proxy-flannel
```

在接纳开发工作负载之前，使用临时的 Linux 和 Windows Pod 测试以下所有路径：

1. Linux Pod 到 Windows Pod IP。
2. Windows Pod 到 Linux Pod IP。
3. 双向的 DNS 和 ClusterIP。
4. Windows Pod 到 `kubernetes.default.svc`。
5. 经由每个 Linux 和 Windows 底层网络地址的 NodePort。
6. Linux 网络策略的放行和拒绝行为。
7. 在不重建工作负载的情况下重启 Flannel、kube-proxy 和 kubelet。
8. 使用 `curl.exe --noproxy '*'`、正常证书校验和连接超时访问公网 HTTP 和 HTTPS；并与主机对同一 URL 的请求进行比较。
9. Pod 访问选中自身的 <KubernetesService />，与访问另一个 Pod 的普通 ClusterIP 分开测试。

记录结果后删除测试命名空间。

## DaemonSet 调度审计 {#daemonset-scheduling-audit}

通配 toleration 会让 <TechWindows /> taint 失效。接入<KubernetesNode>节点</KubernetesNode>后，审计集群中所有的 DaemonSet：

```sh
kubectl get daemonsets -A -o wide
kubectl get pods -A --field-selector spec.nodeName=<windows-node-name> -o wide
```

为所有缺少 OS 选择器的仅限 <TechLinux /> 的 DaemonSet 打补丁：

```sh
kubectl -n <namespace> patch daemonset <name> --type merge --patch-file - <<'EOF'
spec:
  template:
    spec:
      nodeSelector:
        kubernetes.io/os: linux
EOF
```

该 DaemonSet 会在它的 Linux 节点上滚动重启。

## 重置与重试 {#reset-and-retry}

如果一次失败的实验留下了过期的 CNI 或 HNS 状态，在重置主机之前先 drain 并删除 Windows <KubernetesNode>Node</KubernetesNode> 对象。备份相关目录和 HNS 清单，然后停止服务：

```powershell
Stop-Service kube-proxy-flannel,kubelet,flanneld,containerd
C:\k\kubeadm.exe reset --force
```

确认没有工作负载使用该实验网络之后，只删除名为 `cbr0` 的 HNS 网络。不要批量删除 HNS 网络，因为 Hyper-V、WSL 和 Default Switch 可能共用这台主机：

```powershell
$network = Get-HnsNetwork | Where-Object Name -eq 'cbr0'
if ($network) {
  Get-HnsEndpoint |
    Where-Object VirtualNetwork -eq $network.Id |
    Remove-HnsEndpoint
  $network | Remove-HnsNetwork
}
```

把过期的 `C:\run\flannel` 子网文件和 `C:\var\lib\cni\networks\cbr0` 分配状态移动到带时间戳的备份中，而不是删除范围较大的父目录。启动 <TechContainerd />，获取一个新的短期 join token，然后重新执行 join。

## 已知限制 {#known-limitations}

- Windows 11 不在上游 <Kubernetes /> Windows 节点支持矩阵之内。
- 在这种拓扑中，Cilium 不管理 <TechWindows /> endpoint，也不对其执行策略。
- 需要拥有主 CNI 或封装设备的 Cilium 功能，在链式原生路由模式下可能不可用。
- Windows host-gw 依赖稳定的底层网络地址和对称路由。
- 测试用 Windows 11 上的 NAT 回程路径故障已通过[路由出站变通方案](#windows-public-egress-and-the-routed-workaround)绕过；但另一个 Pod 访问自身 Service 的 hairpin 故障仍未解决。
- Windows 容器的主机与镜像兼容性要求比 <TechLinux /> 容器更严格。
- 在依赖该<KubernetesNode>节点</KubernetesNode>进行无人值守的开发之前，服务重启成功不能代替一次受控的重启测试。
- Windows <RcWorkspace /> 需要专用的 Windows 镜像，以及同时支持 Linux 和 Windows 挂载 <RcRepository />/<RcWorktree /> 卷的存储。

## 下一步 {#next-steps}

- [Windows 11](for-windows-11-cluster.md)：在该节点上运行 Workspace。
- [Windows（Virtual Kubelet）](for-windows-hyperv-cluster.md)：用完整桌面会话替代容器。
- [支持矩阵](../support-matrix.md)：Windows Workspace 支持哪些功能。
