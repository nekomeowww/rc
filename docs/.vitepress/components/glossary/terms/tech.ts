import { defineTerms } from '../define'

/** Third-party technologies: what each is and what rc uses it for. See `../index.ts` for what the fields mean and where summaries come from. */
export const techTerms = defineTerms({ kind: 'tech' }, [
  {
    id: 'docker',
    component: 'TechDocker',
    name: 'Docker',
    aliases: { en: ['dockerd', 'Docker-in-Docker', 'DinD'] },
    icon: 'i-devicon-docker',
    summary: {
      'en': 'Container engine. rc can run dockerd in a sidecar next to a Workspace.',
      'zh-Hans': '容器引擎。rc 可以在 Workspace 旁的 sidecar 中运行 dockerd。',
    },
    links: {
      guide: 'guide/deploy/features/docker.md',
      reference: 'https://docs.docker.com/',
    },
  },
  {
    id: 'git',
    component: 'TechGit',
    iconOnly: true,
    name: 'Git',
    icon: 'i-devicon-git',
    summary: {
      'en': 'Distributed version control. A Repository mirrors a Git remote, and each Worktree has its own Git repository.',
      'zh-Hans': '分布式版本控制系统。Repository 镜像一个 Git 远端，每个 Worktree 都有自己的 Git 仓库。',
    },
    links: {
      guide: 'guide/cli/repo.md',
      reference: 'https://git-scm.com/',
    },
  },
  {
    id: 'go',
    component: 'TechGo',
    iconOnly: true,
    name: 'Go',
    aliases: { en: ['Golang'] },
    icon: 'i-devicon-go',
    summary: {
      'en': 'Programming language. An environment can install a Go toolchain.',
      'zh-Hans': '编程语言。环境可以安装 Go 工具链。',
    },
    links: {
      guide: 'guide/environments/examples/go-toolchain.md',
      reference: 'https://go.dev/',
    },
  },
  {
    id: 'nodejs',
    component: 'TechNodejs',
    iconOnly: true,
    name: 'Node.js',
    icon: 'i-devicon-nodejs',
    summary: {
      'en': 'JavaScript runtime. An environment can install a Node.js toolchain.',
      'zh-Hans': 'JavaScript 运行时。环境可以安装 Node.js 工具链。',
    },
    links: {
      guide: 'guide/environments/examples/nodejs-and-python.md',
      reference: 'https://nodejs.org/',
    },
  },
  {
    id: 'python',
    component: 'TechPython',
    iconOnly: true,
    name: 'Python',
    icon: 'i-devicon-python',
    summary: {
      'en': 'Programming language. An environment can install a Python toolchain.',
      'zh-Hans': '编程语言。环境可以安装 Python 工具链。',
    },
    links: {
      guide: 'guide/environments/examples/nodejs-and-python.md',
      reference: 'https://www.python.org/',
    },
  },
  {
    id: 'pytorch',
    component: 'TechPyTorch',
    iconOnly: true,
    name: 'PyTorch',
    icon: 'i-devicon-pytorch',
    summary: {
      'en': 'Machine learning framework. The PyTorch example builds an environment for GPU Workspaces.',
      'zh-Hans': '机器学习框架。PyTorch 示例为 GPU Workspace 构建一个环境。',
    },
    links: {
      guide: 'guide/environments/examples/pytorch.md',
      reference: 'https://pytorch.org/',
    },
  },
  {
    id: 'gvisor',
    component: 'TechGvisor',
    name: 'gVisor',
    aliases: { en: ['runsc'] },
    icon: 'i-mingcute-shield-shape-line',
    logo: 'gvisor',
    summary: {
      'en': 'A container runtime with an application kernel in user space. rc can run Workspaces on it.',
      'zh-Hans': '在用户空间提供应用内核的容器运行时。rc 可以在它上面运行 Workspace。',
    },
    links: {
      guide: 'guide/deploy/runtimes/gvisor.md',
      reference: 'https://gvisor.dev/',
    },
  },
  {
    id: 'kata',
    component: 'TechKata',
    name: 'Kata Containers',
    aliases: { en: ['Kata'] },
    icon: 'i-mingcute-box-line',
    logo: 'kata-containers',
    summary: {
      'en': 'A container runtime that runs each Pod in a lightweight virtual machine. rc can run Workspaces on it.',
      'zh-Hans': '把每个 Pod 放进轻量虚拟机里运行的容器运行时。rc 可以在它上面运行 Workspace。',
    },
    links: {
      guide: 'guide/deploy/runtimes/kata.md',
      reference: 'https://katacontainers.io/',
    },
  },
  {
    id: 'runc',
    component: 'TechRunc',
    name: 'runc',
    icon: 'i-mingcute-box-2-line',
    logo: 'runc',
    summary: {
      'en': 'The default OCI container runtime, sharing the host kernel. rc can run Workspaces on it.',
      'zh-Hans': '默认的 OCI 容器运行时，与宿主机共享内核。rc 可以在它上面运行 Workspace。',
    },
    links: {
      guide: 'guide/deploy/runtimes/runc.md',
      reference: 'https://github.com/opencontainers/runc',
    },
  },
  {
    id: 'sysbox',
    component: 'TechSysbox',
    name: 'Sysbox',
    icon: 'i-mingcute-box-3-line',
    logo: 'sysbox',
    summary: {
      'en': 'A container runtime that lets containers run system software such as Docker without privileges. rc can run Workspaces on it.',
      'zh-Hans': '让容器无需特权即可运行 Docker 等系统软件的容器运行时。rc 可以在它上面运行 Workspace。',
    },
    links: {
      guide: 'guide/deploy/runtimes/sysbox.md',
      reference: 'https://github.com/nestybox/sysbox',
    },
  },
  {
    id: 'containerd',
    component: 'TechContainerd',
    name: 'containerd',
    icon: 'i-devicon-containerd',
    summary: {
      'en': 'The container runtime daemon that Kubernetes nodes commonly use to run containers.',
      'zh-Hans': 'Kubernetes 节点常用来运行容器的容器运行时守护进程。',
    },
    links: {
      guide: 'guide/deploy/support-matrix.md',
      reference: 'https://containerd.io/',
    },
  },
  {
    id: 'helm',
    component: 'TechHelm',
    name: 'Helm',
    aliases: { en: ['Helm chart'] },
    icon: 'i-devicon-helm',
    summary: {
      'en': 'The Kubernetes package manager. rc is installed with a Helm chart.',
      'zh-Hans': 'Kubernetes 的包管理器。rc 通过 Helm chart 安装。',
    },
    links: {
      guide: 'configuration/helm.md',
      reference: 'https://helm.sh/',
    },
  },
  {
    id: 'kvm',
    component: 'TechKVM',
    name: 'KVM',
    aliases: { en: ['/dev/kvm'] },
    icon: 'i-devicon-linux',
    summary: {
      'en': 'The Linux kernel\'s virtual machine support. needy Actor runner Pods need /dev/kvm.',
      'zh-Hans': 'Linux 内核的虚拟机支持。needy Actor 的 runner Pod 需要 /dev/kvm。',
    },
    links: {
      guide: 'guide/deploy/features/kvm.md',
      reference: 'https://linux-kvm.org/',
    },
  },
  {
    id: 'lxcfs',
    component: 'TechLXCFS',
    name: 'LXCFS',
    icon: 'i-devicon-linux',
    summary: {
      'en': 'A FUSE file system that shows a container its own memory, CPUs, uptime, and load.',
      'zh-Hans': '一个 FUSE 文件系统，让容器看到自己的内存、CPU、运行时间和负载。',
    },
    links: {
      guide: 'guide/deploy/features/lxcfs.md',
      reference: 'https://github.com/lxc/lxcfs',
    },
  },
  {
    id: 'firecracker',
    component: 'TechFirecracker',
    name: 'Firecracker',
    icon: 'i-devicon-linux',
    summary: {
      'en': 'A KVM-based microVM monitor. A needy Actor\'s driving program runs in a Firecracker VM.',
      'zh-Hans': '基于 KVM 的 microVM 监视器。needy Actor 的驱动程序运行在 Firecracker VM 中。',
    },
    links: {
      guide: 'guide/deploy/features/kvm.md',
      reference: 'https://firecracker-microvm.github.io/',
    },
  },
  {
    id: 'e2b',
    component: 'TechE2B',
    name: 'E2B',
    aliases: { en: ['E2B SDK', 'envd'] },
    icon: 'i-mingcute-code-line',
    summary: {
      'en': 'A sandbox SDK. rc-kube serves the E2B envd protocol, so E2B clients can use a Workspace.',
      'zh-Hans': '沙箱 SDK。rc-kube 提供 E2B envd 协议，所以 E2B 客户端可以使用 Workspace。',
    },
    links: {
      guide: 'guide/connect/e2b.md',
      reference: 'https://github.com/e2b-dev/e2b',
    },
  },
  {
    id: 'opensandbox',
    component: 'TechOpenSandbox',
    name: 'OpenSandbox',
    aliases: { en: ['OpenSandbox SDK', 'execd'] },
    icon: 'i-mingcute-code-line',
    summary: {
      'en': 'A sandbox SDK. rc-kube serves the OpenSandbox execd protocol, so OpenSandbox clients can use a Workspace.',
      'zh-Hans': '沙箱 SDK。rc-kube 提供 OpenSandbox execd 协议，所以 OpenSandbox 客户端可以使用 Workspace。',
    },
    links: {
      guide: 'guide/connect/opensandbox.md',
      reference: 'https://github.com/alibaba/OpenSandbox',
    },
  },
  {
    id: 'ssh',
    component: 'TechSSH',
    name: 'SSH',
    aliases: { en: ['OpenSSH'] },
    icon: 'i-devicon-ssh',
    summary: {
      'en': 'The Secure Shell protocol. rc-kube serves SSH behind the Sandbox Gateway.',
      'zh-Hans': 'Secure Shell 协议。rc-kube 在 Sandbox Gateway 之后提供 SSH。',
    },
    links: {
      guide: 'guide/connect/ssh.md',
      reference: 'https://www.openssh.com/',
    },
  },
  {
    id: 'dev-container',
    component: 'TechDevContainer',
    name: 'Dev Container',
    aliases: { en: ['Dev Containers', 'devcontainer.json', 'Dev Container Feature', 'Dev Container Features'] },
    icon: 'i-devicon-developmentcontainers',
    summary: {
      'en': 'The Development Container specification. An EnvSpec can be imported from devcontainer.json and reference Dev Container Features.',
      'zh-Hans': '开发容器规范。EnvSpec 可以从 devcontainer.json 导入，并引用 Dev Container Feature。',
    },
    links: {
      guide: 'guide/environments/examples/devcontainer.md',
      reference: 'https://containers.dev/',
    },
  },
  {
    id: 'opentelemetry',
    component: 'TechOpenTelemetry',
    name: 'OpenTelemetry',
    aliases: { en: ['OTel'] },
    icon: 'i-devicon-opentelemetry',
    summary: {
      'en': 'The observability standard for traces and metrics. The manager exports both through it.',
      'zh-Hans': '用于链路追踪和指标的可观测性标准。manager 通过它导出这两者。',
    },
    links: {
      guide: 'guide/operate/observability.md',
      reference: 'https://opentelemetry.io/',
    },
  },
  {
    id: 'prometheus',
    component: 'TechPrometheus',
    name: 'Prometheus',
    icon: 'i-devicon-prometheus',
    summary: {
      'en': 'Monitoring system and time series database that can scrape rc metrics.',
      'zh-Hans': '可以抓取 rc 指标的监控系统和时序数据库。',
    },
    links: {
      guide: 'guide/operate/observability.md',
      reference: 'https://prometheus.io/',
    },
  },
  {
    id: 'linux',
    component: 'TechLinux',
    name: 'Linux',
    icon: 'i-devicon-linux',
    summary: {
      'en': 'The operating system of most Kubernetes nodes and Workspaces.',
      'zh-Hans': '大多数 Kubernetes 节点和 Workspace 的操作系统。',
    },
    links: {
      guide: 'guide/deploy/targets/devices.md#linux',
      reference: 'https://www.kernel.org/',
    },
  },
  {
    id: 'macos',
    component: 'TechMacOS',
    name: 'macOS',
    icon: 'i-devicon-apple',
    summary: {
      'en': 'Apple\'s desktop operating system. rc has a guide for macOS cluster targets.',
      'zh-Hans': 'Apple 的桌面操作系统。rc 有一份针对 macOS 集群目标的指南。',
    },
    links: {
      guide: 'guide/deploy/targets/for-macos-cluster.md',
      reference: 'https://www.apple.com/macos/',
    },
  },
  {
    id: 'windows',
    component: 'TechWindows',
    name: 'Windows',
    icon: 'i-devicon-windows11',
    summary: {
      'en': 'Microsoft\'s operating system. rc has guides for Windows 11 cluster and worker targets.',
      'zh-Hans': 'Microsoft 的操作系统。rc 有针对 Windows 11 集群和工作节点目标的指南。',
    },
    links: {
      guide: 'guide/deploy/targets/for-windows-11-cluster.md',
      reference: 'https://www.microsoft.com/windows',
    },
  },
  {
    id: 'android',
    component: 'TechAndroid',
    name: 'Android',
    icon: 'i-devicon-android',
    summary: {
      'en': 'Mobile operating system. Android emulator Devices are proposed: the API accepts the driver, but rc does not run it yet.',
      'zh-Hans': '移动操作系统。Android 模拟器 Device 仍是提议：API 接受该驱动，但 rc 尚未运行它。',
    },
    links: {
      guide: 'guide/deploy/targets/devices.md#devices',
      reference: 'https://www.android.com/',
    },
    proposed: true,
  },
  {
    id: 'raspberry-pi',
    component: 'TechRaspberryPi',
    name: 'Raspberry Pi',
    icon: 'i-devicon-raspberrypi',
    summary: {
      'en': 'Single-board computer. Raspberry Pi Device targets are proposed; rc does not run them yet.',
      'zh-Hans': '单板计算机。Raspberry Pi Device 目标仍是提议，rc 尚未运行它们。',
    },
    links: {
      guide: 'guide/deploy/targets/devices.md#devices',
      reference: 'https://www.raspberrypi.com/',
    },
    proposed: true,
  },
  {
    id: 'x86sim',
    component: 'TechX86sim',
    name: 'x86sim',
    icon: 'i-devicon-apple',
    summary: {
      'en': 'The rootless, KVM-free Apple simulator that the x86Sim Device driver runs for iOS simulators.',
      'zh-Hans': '无需 root 和 KVM 的 Apple 模拟器，x86Sim Device 驱动用它运行 iOS 模拟器。',
    },
    links: {
      guide: 'guide/deploy/targets/devices.md#devices',
      reference: 'reference/crds/devices/device.md',
    },
  },
  {
    id: 's3',
    component: 'TechS3',
    name: 'S3',
    aliases: { en: ['Amazon S3'] },
    icon: 'i-devicon-amazonwebservices',
    summary: {
      'en': 'Object storage API. The storage archive can save Workspace homes to an S3 bucket.',
      'zh-Hans': '对象存储 API。存储归档可以把 Workspace 的 home 保存到 S3 存储桶。',
    },
    links: {
      guide: 'guide/operate/storage-archive.md',
      reference: 'https://aws.amazon.com/s3/',
    },
  },
  {
    id: 'vscode',
    component: 'TechVSCode',
    iconOnly: true,
    name: 'VS Code',
    aliases: { en: ['Visual Studio Code'] },
    icon: 'i-devicon-vscode',
    summary: {
      'en': 'Code editor. It can open a Workspace over SSH.',
      'zh-Hans': '代码编辑器。它可以通过 SSH 打开 Workspace。',
    },
    links: {
      guide: 'guide/connect/ssh.md',
      reference: 'https://code.visualstudio.com/',
    },
  },
])
