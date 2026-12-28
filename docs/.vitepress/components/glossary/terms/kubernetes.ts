import type { Localized } from '../types'

import { defineTerms } from '../define'

const k8s = (path: string): Localized<string> => ({
  'en': `https://kubernetes.io/docs/${path}`,
  'zh-Hans': `https://kubernetes.io/zh-cn/docs/${path}`,
})

/** Standard Kubernetes terms. Summaries restate the linked kubernetes.io page. */
export const kubernetesTerms = defineTerms({ kind: 'kubernetes', icon: 'i-devicon-kubernetes' }, [
  {
    id: 'kubernetes',
    component: 'Kubernetes',
    name: 'Kubernetes',
    aliases: { en: ['K8s'] },
    summary: {
      'en': 'The container orchestration system rc runs on. Every rc object is a Kubernetes custom resource.',
      'zh-Hans': 'rc 所运行的容器编排系统。每个 rc 对象都是一个 Kubernetes 自定义资源。',
    },
    links: {
      concept: k8s('concepts/overview/'),
      guide: 'guide/deploy/README.md',
    },
  },
  {
    id: 'pod',
    component: 'KubernetesPod',
    name: 'Pod',
    aliases: { en: ['Pods'] },
    summary: {
      'en': 'The smallest deployable unit in Kubernetes: one or more containers that share storage and network.',
      'zh-Hans': 'Kubernetes 中最小的可部署单元：共享存储和网络的一个或多个容器。',
    },
    links: { concept: k8s('concepts/workloads/pods/') },
  },
  {
    id: 'configmap',
    component: 'KubernetesConfigMap',
    name: 'ConfigMap',
    aliases: { en: ['ConfigMaps'] },
    summary: {
      'en': 'A Kubernetes object that stores non-confidential configuration as key-value pairs.',
      'zh-Hans': '以键值对形式保存非机密配置的 Kubernetes 对象。',
    },
    links: {
      concept: k8s('concepts/configuration/configmap/'),
      guide: 'configuration/manager-config.md',
    },
  },
  {
    id: 'secret',
    component: 'KubernetesSecret',
    name: 'Secret',
    aliases: { en: ['Secrets'] },
    summary: {
      'en': 'A Kubernetes object that holds a small amount of sensitive data, such as a token or a key.',
      'zh-Hans': '保存少量敏感数据（例如令牌或密钥）的 Kubernetes 对象。',
    },
    links: {
      concept: k8s('concepts/configuration/secret/'),
      guide: 'guide/operate/security/credentials.md',
    },
  },
  {
    id: 'pvc',
    component: 'KubernetesPVC',
    name: 'PVC',
    aliases: { en: ['PVCs', 'PersistentVolumeClaim', 'PersistentVolumeClaims'] },
    summary: {
      'en': 'A PersistentVolumeClaim: a request for storage that a Pod mounts. rc keeps Repositories, Worktrees, and homes on PVCs.',
      'zh-Hans': 'PersistentVolumeClaim：Pod 挂载的存储请求。rc 把 Repository、Worktree 和 home 存放在 PVC 上。',
    },
    links: {
      concept: k8s('concepts/storage/persistent-volumes/'),
      guide: 'guide/operate/storage-volumes.md',
    },
  },
  {
    id: 'storageclass',
    component: 'KubernetesStorageClass',
    name: 'StorageClass',
    aliases: { en: ['StorageClasses'] },
    summary: {
      'en': 'Describes a class of storage that a cluster offers and how volumes of that class are provisioned.',
      'zh-Hans': '描述集群提供的一类存储，以及如何为这一类存储制备卷。',
    },
    links: {
      concept: k8s('concepts/storage/storage-classes/'),
      guide: 'guide/operate/storage-volumes.md',
    },
  },
  {
    id: 'csi',
    component: 'KubernetesCSI',
    name: 'CSI',
    aliases: { en: ['Container Storage Interface', 'CSI driver', 'CSI drivers'] },
    summary: {
      'en': 'The Container Storage Interface: the standard that storage drivers implement for Kubernetes. Worktrees use CSI volume clones.',
      'zh-Hans': '容器存储接口：存储驱动为 Kubernetes 实现的标准。Worktree 使用 CSI 卷克隆。',
    },
    links: {
      concept: k8s('concepts/storage/volumes/'),
      guide: 'guide/operate/storage-volumes.md',
    },
  },
  {
    id: 'volume-clone',
    component: 'KubernetesCSIVolumeClone',
    name: { 'en': 'CSI volume clone', 'zh-Hans': 'CSI 卷克隆' },
    aliases: { 'en': ['CSI volume clones', 'volume clone', 'volume clones'], 'zh-Hans': ['卷克隆'] },
    summary: {
      'en': 'A new PVC created with an existing PVC as its data source, so it starts as a copy of that volume.',
      'zh-Hans': '以已有 PVC 作为数据源创建的新 PVC，因此它一开始就是那个卷的副本。',
    },
    links: {
      concept: k8s('concepts/storage/volume-pvc-datasource/'),
      guide: 'guide/operate/storage-volumes.md',
    },
  },
  {
    id: 'volumesnapshot',
    component: 'KubernetesVolumeSnapshot',
    name: 'VolumeSnapshot',
    aliases: { en: ['VolumeSnapshots'] },
    summary: {
      'en': 'A point-in-time copy of a volume, taken through a CSI driver.',
      'zh-Hans': '通过 CSI 驱动创建的卷在某一时刻的副本。',
    },
    links: {
      concept: k8s('concepts/storage/volume-snapshots/'),
      guide: 'guide/operate/storage-archive.md',
    },
  },
  {
    id: 'runtimeclass',
    component: 'KubernetesRuntimeClass',
    name: 'RuntimeClass',
    aliases: { en: ['RuntimeClasses'] },
    summary: {
      'en': 'Selects the container runtime configuration that runs a Pod\'s containers, such as runc, gVisor, or Kata.',
      'zh-Hans': '选择运行 Pod 容器的容器运行时配置，例如 runc、gVisor 或 Kata。',
    },
    links: {
      concept: k8s('concepts/containers/runtime-class/'),
      guide: 'guide/deploy/runtimes/README.md',
    },
  },
  {
    id: 'node',
    component: 'KubernetesNode',
    name: 'Node',
    aliases: { 'en': ['Nodes'], 'zh-Hans': ['节点'] },
    summary: {
      'en': 'A virtual or physical machine in a Kubernetes cluster that runs Pods.',
      'zh-Hans': 'Kubernetes 集群中运行 Pod 的虚拟机或物理机。',
    },
    links: { concept: k8s('concepts/architecture/nodes/') },
  },
  {
    id: 'service',
    component: 'KubernetesService',
    name: 'Service',
    aliases: { en: ['Services'] },
    summary: {
      'en': 'Exposes a set of Pods behind one stable network endpoint.',
      'zh-Hans': '把一组 Pod 暴露在一个稳定的网络端点之后。',
    },
    links: { concept: k8s('concepts/services-networking/service/') },
  },
  {
    id: 'job',
    component: 'KubernetesJob',
    name: 'Job',
    aliases: { en: ['Jobs'] },
    summary: {
      'en': 'Runs Pods until a set number of them complete successfully.',
      'zh-Hans': '运行 Pod，直到指定数量的 Pod 成功完成。',
    },
    links: { concept: k8s('concepts/workloads/controllers/job/') },
  },
  {
    id: 'deployment',
    component: 'KubernetesDeployment',
    name: 'Deployment',
    aliases: { en: ['Deployments'] },
    summary: {
      'en': 'Keeps a set of identical Pods running and rolls out changes to them.',
      'zh-Hans': '让一组相同的 Pod 保持运行，并对它们滚动发布变更。',
    },
    links: {
      concept: k8s('concepts/workloads/controllers/deployment/'),
      guide: 'guide/deploy/installation.md',
    },
  },
  {
    id: 'namespace',
    component: 'KubernetesNamespace',
    name: 'Namespace',
    aliases: { 'en': ['Namespaces'], 'zh-Hans': ['命名空间'] },
    summary: {
      'en': 'Groups resources within one cluster. Names must be unique inside a namespace.',
      'zh-Hans': '在一个集群内对资源分组。名称在命名空间内必须唯一。',
    },
    links: { concept: k8s('concepts/overview/working-with-objects/namespaces/') },
  },
  {
    id: 'serviceaccount',
    component: 'KubernetesServiceAccount',
    name: 'ServiceAccount',
    aliases: { en: ['ServiceAccounts'] },
    summary: {
      'en': 'An identity for processes that run in Pods, used to authenticate to the Kubernetes API.',
      'zh-Hans': '在 Pod 中运行的进程的身份，用于向 Kubernetes API 认证。',
    },
    links: { concept: k8s('concepts/security/service-accounts/') },
  },
  {
    id: 'crd',
    component: 'KubernetesCRD',
    name: 'CRD',
    aliases: { 'en': ['CRDs', 'CustomResourceDefinition', 'CustomResourceDefinitions', 'custom resource', 'custom resources'], 'zh-Hans': ['自定义资源'] },
    summary: {
      'en': 'A CustomResourceDefinition adds a new resource kind to the Kubernetes API. rc defines its objects this way.',
      'zh-Hans': 'CustomResourceDefinition 向 Kubernetes API 添加新的资源类型。rc 的对象都是这样定义的。',
    },
    links: {
      concept: k8s('concepts/extend-kubernetes/api-extension/custom-resources/'),
      reference: 'reference/crds/README.md',
    },
  },
  {
    id: 'dra',
    component: 'KubernetesDRA',
    name: 'DRA',
    aliases: { 'en': ['Dynamic Resource Allocation', 'ResourceClaim', 'ResourceClaims'], 'zh-Hans': ['动态资源分配'] },
    summary: {
      'en': 'Dynamic Resource Allocation: Pods request devices such as GPUs through ResourceClaims.',
      'zh-Hans': '动态资源分配：Pod 通过 ResourceClaim 请求 GPU 等设备。',
    },
    links: {
      concept: k8s('concepts/scheduling-eviction/dynamic-resource-allocation/'),
      guide: 'guide/deploy/features/gpu.md',
    },
  },
  {
    id: 'imagevolume',
    component: 'KubernetesImageVolume',
    name: 'ImageVolume',
    aliases: { en: ['ImageVolumes', 'image volume', 'image volumes'] },
    summary: {
      'en': 'A volume that mounts the content of an OCI image read-only. rc mounts rc-kube into Pods this way.',
      'zh-Hans': '以只读方式挂载 OCI 镜像内容的卷。rc 用这种方式把 rc-kube 挂载进 Pod。',
    },
    links: {
      concept: k8s('tasks/configure-pod-container/image-volumes/'),
      guide: 'configuration/components.md#rc-kube',
    },
  },
  {
    id: 'kubectl',
    component: 'KubernetesKubectl',
    name: 'kubectl',
    summary: {
      'en': 'The Kubernetes command line tool. It reads and changes rc objects like any other resource.',
      'zh-Hans': 'Kubernetes 命令行工具。它像对待其他资源一样读取和修改 rc 对象。',
    },
    links: { concept: k8s('reference/kubectl/') },
  },
])
