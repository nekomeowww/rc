import type { SidebarItem, ThemeConfig } from '@proj-airi/vitepress-theme'

import { fileURLToPath } from 'node:url'

import unocss from 'unocss/vite'

import { themeMarkdownOptions, themeVitePlugins, transformPageData } from '@proj-airi/vitepress-theme/node'
import { defineConfig } from 'vitepress'

import { mermaidFences } from './markdown/mermaid.ts'
import { repositoryLinks } from './markdown/repository-links.ts'
import { glossaryTags } from './markdown/glossary.ts'
import { tableFrames } from './markdown/tables.ts'
import { cjkFont } from './plugins/cjk-font.ts'

const repositoryURL = 'https://github.com/nekomeowww/rc'
const repositoryRoot = fileURLToPath(new URL('../../', import.meta.url))
const srcDir = fileURLToPath(new URL('../content/', import.meta.url))

const themeMarkdown = themeMarkdownOptions()

/** Labels of one locale. Both locales share the same page tree. */
interface Labels {
  docs: string
  changelog: string
  releases: string
  ecosystem: string
  guide: string
  getStarted: string
  overview: string
  quickStart: string
  concepts: string
  features: string
  cli: string
  dataPlane: string
  deployFeatures: string
  docker: string
  kvm: string
  devices: string
  environments: string
  envWrite: string
  envBuild: string
  chooseRuntime: string
  untested: string
  envCapture: string
  envUse: string
  envExamples: string
  envExampleGo: string
  envExampleDotfiles: string
  envExamplePrefix: string
  envSpec: string
  connect: string
  connectOverview: string
  ssh: string
  e2b: string
  opensandbox: string
  deploy: string
  installation: string
  deploymentGuide: string
  supportMatrix: string
  gpu: string
  storageVolumes: string
  runtimes: string
  storage: string
  warmPools: string
  registries: string
  lxcfs: string
  targets: string
  macos: string
  windows: string
  hyperv: string
  windowsWorker: string
  experimental: string
  headless: string
  operate: string
  rollouts: string
  observability: string
  performance: string
  doctor: string
  useCases: string
  guiApps: string
  configuration: string
  components: string
  helm: string
  managerConfig: string
  runtimeDefinitions: string
  security: string
  isolation: string
  gateway: string
  credentials: string
  reference: string
  crds: string
  crdConfigs: string
  crdRepositories: string
  crdWorkspaces: string
  crdDevices: string
  cliReference: string
  helmValues: string
  labels: string
  developer: string
  contributing: string
  projectStructure: string
  testing: string
  unitTests: string
  e2eTests: string
  benchmarks: string
  tooling: string
  editLink: string
}

const en: Labels = {
  docs: 'Docs',
  changelog: 'Changelog',
  releases: 'Releases',
  ecosystem: 'Ecosystem',
  guide: 'Guide',
  getStarted: 'Get Started',
  overview: 'Overview',
  quickStart: 'Quick Start',
  concepts: 'Concepts',
  features: 'Features',
  cli: 'CLI',
  dataPlane: 'Prerequisites',
  deployFeatures: 'Features',
  docker: 'Docker (DinD)',
  kvm: 'KVM',
  devices: 'Devices & Runtimes',
  environments: 'Environments',
  envWrite: 'Write an EnvSpec',
  envBuild: 'Create & Build',
  chooseRuntime: 'Choose a Runtime',
  untested: 'Untested',
  envCapture: 'Interactive',
  envUse: 'Attach & Activate',
  envExamples: 'Examples',
  envExampleGo: 'Go Toolchain',
  envExampleDotfiles: 'System Packages & Dotfiles',
  envExamplePrefix: 'Fill a Prefix by Hand',
  envSpec: 'EnvSpec',
  connect: 'Connect',
  connectOverview: 'Protocols & SDKs',
  ssh: 'SSH',
  e2b: 'E2B SDK (envd)',
  opensandbox: 'OpenSandbox SDK (execd)',
  deploy: 'Deploy',
  installation: 'Installation',
  deploymentGuide: 'Deployment Guide',
  supportMatrix: 'Support Matrix',
  gpu: 'GPUs',
  storageVolumes: 'Filesystem & Block Volumes',
  runtimes: 'Runtimes',
  storage: 'Archives & Snapshots',
  warmPools: 'Warm Pools',
  registries: 'Registries & Upgrades',
  lxcfs: 'LXCFS',
  targets: 'Platforms',
  macos: 'macOS (Virtual Kubelet)',
  windows: 'Windows 11',
  hyperv: 'Windows (Virtual Kubelet)',
  windowsWorker: 'Windows 11 Node Setup',
  experimental: 'Experimental',
  headless: 'Headless',
  operate: 'Operate',
  rollouts: 'Progressive Rollouts',
  observability: 'Observability',
  performance: 'Performance',
  doctor: 'Doctor',
  useCases: 'Use Cases',
  guiApps: 'Run GUI Applications',
  configuration: 'Configuration',
  components: 'Components',
  helm: 'Helm Chart',
  managerConfig: 'Manager Configuration',
  runtimeDefinitions: 'Runtime Definitions',
  security: 'Security',
  isolation: 'Isolation',
  gateway: 'Sandbox Gateway & mTLS',
  credentials: 'Credentials',
  reference: 'Reference',
  crds: 'Custom Resources',
  crdConfigs: 'Configs',
  crdRepositories: 'Repositories',
  crdWorkspaces: 'Workspaces',
  crdDevices: 'Devices',
  cliReference: 'Command Line',
  helmValues: 'Helm Values',
  labels: 'Labels & Annotations',
  developer: 'Developer',
  contributing: 'Contributing',
  projectStructure: 'Project Structure',
  testing: 'Testing',
  unitTests: 'Unit & Integration Tests',
  e2eTests: 'End-to-End Tests',
  benchmarks: 'Benchmarks',
  tooling: 'Tooling',
  editLink: 'Edit this page on GitHub',
}

const zhHans: Labels = {
  docs: '文档',
  changelog: '更新日志',
  releases: '版本发布',
  ecosystem: '生态',
  guide: '指南',
  getStarted: '开始使用',
  overview: '概览',
  quickStart: '快速开始',
  concepts: '核心概念',
  features: '功能特性',
  cli: 'CLI',
  dataPlane: '前提条件',
  deployFeatures: '功能特性',
  docker: 'Docker（DinD）',
  kvm: 'KVM',
  devices: '设备与运行时',
  environments: '环境',
  envWrite: '编写 EnvSpec',
  envBuild: '创建与构建',
  chooseRuntime: '选择运行时',
  untested: '未测试',
  envCapture: '交互式',
  envUse: '挂载与激活',
  envExamples: '示例',
  envExampleGo: 'Go 工具链',
  envExampleDotfiles: '系统软件包与 dotfiles',
  envExamplePrefix: '手动填充 Prefix 环境',
  envSpec: 'EnvSpec',
  connect: '连接',
  connectOverview: '协议与 SDK',
  ssh: 'SSH',
  e2b: 'E2B SDK（envd）',
  opensandbox: 'OpenSandbox SDK（execd）',
  deploy: '部署',
  installation: '安装',
  deploymentGuide: '部署指南',
  supportMatrix: '支持矩阵',
  gpu: 'GPU',
  storageVolumes: '文件系统卷与块设备卷',
  runtimes: '运行时',
  storage: '归档与快照',
  warmPools: '预热池',
  registries: '镜像仓库与升级',
  lxcfs: 'LXCFS',
  targets: '平台',
  macos: 'macOS（Virtual Kubelet）',
  windows: 'Windows 11',
  hyperv: 'Windows（Virtual Kubelet）',
  windowsWorker: 'Windows 11 节点配置',
  experimental: '实验性',
  headless: '无桌面',
  operate: '运维',
  rollouts: '渐进式发布',
  observability: '可观测性',
  performance: '性能',
  doctor: 'Doctor',
  useCases: '使用场景',
  guiApps: '运行 GUI 应用',
  configuration: '配置',
  components: '组件',
  helm: 'Helm Chart',
  managerConfig: 'Manager 配置',
  runtimeDefinitions: 'Runtime Definition',
  security: '安全',
  isolation: '隔离',
  gateway: 'Sandbox Gateway 与 mTLS',
  credentials: '凭据',
  reference: '参考',
  crds: '自定义资源',
  crdConfigs: '配置类',
  crdRepositories: '仓库类',
  crdWorkspaces: '工作区类',
  crdDevices: '设备类',
  cliReference: '命令行',
  helmValues: 'Helm Values',
  labels: '标签与注解',
  developer: '开发者',
  contributing: '贡献指南',
  projectStructure: '项目结构',
  testing: '测试',
  unitTests: '单元测试与集成测试',
  e2eTests: '端到端测试',
  benchmarks: '基准测试',
  tooling: '工具',
  editLink: '在 GitHub 上编辑此页',
}

/**
 * Each top-level group is one tab of the theme's section bar, and its items fill the
 * sidebar while a page of that tab is open. A group's `link` names the folder the tab
 * highlights for, so each tab keeps its pages under one folder.
 */
/** A row of small pills under a sidebar label; the theme renders sidebar text as HTML. */
function badges(...labels: string[]): string {
  return `<span class="rc-sidebar-badges">${labels.map(label => `<span class="rc-sidebar-badge">${label}</span>`).join('')}</span>`
}

function sidebar(prefix: string, t: Labels): SidebarItem[] {
  const guide = `${prefix}/guide`

  return [
    {
      text: t.guide,
      icon: 'i-lucide-book-open',
      link: `${guide}/`,
      items: [
        {
          text: t.getStarted,
          icon: 'i-lucide-rocket',
          items: [
            { text: t.overview, link: `${guide}/` },
            { text: t.features, link: `${guide}/features` },
            { text: t.quickStart, link: `${guide}/quick-start` },
            { text: t.concepts, link: `${guide}/concepts` },
            { text: t.components, link: `${guide}/components/` },
          ],
        },
        {
          text: t.environments,
          collapsed: true,
          icon: 'i-lucide-layers',
          items: [
            { text: t.overview, link: `${guide}/environments/` },
            { text: t.envWrite, link: `${guide}/environments/envspec` },
            { text: t.envBuild, link: `${guide}/environments/build` },
            { text: t.envCapture, link: `${guide}/environments/capture` },
            { text: t.envUse, link: `${guide}/environments/use` },
            {
              text: t.envExamples,
              collapsed: true,
              items: [
                { text: t.overview, link: `${guide}/environments/examples/` },
                { text: 'Node.js & Python', link: `${guide}/environments/examples/nodejs-and-python` },
                { text: t.envExampleGo, link: `${guide}/environments/examples/go-toolchain` },
                { text: t.envExampleDotfiles, link: `${guide}/environments/examples/system-packages-and-dotfiles` },
                { text: 'Dev Container', link: `${guide}/environments/examples/devcontainer` },
                { text: 'PyTorch', link: `${guide}/environments/examples/pytorch` },
                { text: t.envExamplePrefix, link: `${guide}/environments/examples/prefix-by-hand` },
              ],
            },
          ],
        },
        {
          text: t.deploy,
          icon: 'i-lucide-server',
          items: [
            { text: t.installation, link: `${guide}/deploy/installation` },
            { text: t.deploymentGuide, link: `${guide}/deploy/` },
            { text: t.supportMatrix, link: `${guide}/deploy/support-matrix` },
            {
              text: t.deployFeatures,
              collapsed: true,
              items: [
                { text: t.gpu, link: `${guide}/deploy/features/gpu` },
                { text: t.docker, link: `${guide}/deploy/features/docker` },
                { text: t.kvm, link: `${guide}/deploy/features/kvm` },
                { text: t.lxcfs, link: `${guide}/deploy/features/lxcfs` },
              ],
            },
            {
              text: t.runtimes,
              collapsed: true,
              items: [
                { text: t.chooseRuntime, link: `${guide}/deploy/runtimes/` },
                { text: 'runc', link: `${guide}/deploy/runtimes/runc` },
                { text: 'gVisor', link: `${guide}/deploy/runtimes/gvisor` },
                { text: 'Kata Containers', link: `${guide}/deploy/runtimes/kata` },
                { text: 'Sysbox', link: `${guide}/deploy/runtimes/sysbox` },
              ],
            },
            {
              text: t.targets,
              collapsed: true,
              items: [
                { text: t.devices, link: `${guide}/deploy/targets/devices` },
                { text: t.macos, link: `${guide}/deploy/targets/for-macos-cluster` },
                { text: t.hyperv, link: `${guide}/deploy/targets/for-windows-hyperv-cluster` },
                { text: `${t.windows}${badges(t.experimental, t.headless)}`, link: `${guide}/deploy/targets/for-windows-11-cluster` },
                { text: t.windowsWorker, link: `${guide}/deploy/targets/for-windows-11-worker` },
              ],
            },
          ],
        },
        {
          text: t.operate,
          collapsed: true,
          icon: 'i-lucide-activity',
          items: [
            { text: t.overview, link: `${guide}/operate/` },
            { text: t.storageVolumes, link: `${guide}/operate/storage-volumes` },
            { text: t.storage, link: `${guide}/operate/storage-archive` },
            { text: t.warmPools, link: `${guide}/operate/warm-pools` },
            { text: t.registries, link: `${guide}/operate/registries-and-upgrades` },
            { text: t.observability, link: `${guide}/operate/observability` },
            { text: t.performance, link: `${guide}/operate/performance` },
            { text: t.doctor, link: `${guide}/operate/doctor` },
            {
              text: t.security,
              collapsed: true,
              items: [
                { text: t.overview, link: `${guide}/operate/security/` },
                { text: t.isolation, link: `${guide}/operate/security/isolation` },
                { text: t.gateway, link: `${guide}/operate/security/sandbox-gateway` },
                { text: t.credentials, link: `${guide}/operate/security/credentials` },
              ],
            },
          ],
        },
        {
          text: t.connect,
          collapsed: true,
          icon: 'i-lucide-plug',
          items: [
            { text: t.connectOverview, link: `${guide}/connect/` },
            { text: t.dataPlane, link: `${guide}/connect/data-plane` },
            { text: t.ssh, link: `${guide}/connect/ssh` },
            { text: t.e2b, link: `${guide}/connect/e2b` },
            { text: t.opensandbox, link: `${guide}/connect/opensandbox` },
          ],
        },
        {
          text: t.cli,
          collapsed: true,
          icon: 'i-lucide-terminal',
          items: [
            { text: t.overview, link: `${guide}/cli/` },
            ...([
              ['rcctl credentials', 'credentials'],
              ['rcctl repo', 'repo'],
              ['rcctl worktree', 'worktree'],
              ['rcctl env', 'env'],
              ['rcctl workspace', 'workspace'],
              ['rcctl run & exec', 'run-and-exec'],
              ['rcctl ps', 'ps'],
              ['rcctl devices', 'devices'],
              ['rcctl doctor', 'doctor'],
            ] as const).map(([text, page]) => ({ text, link: `${guide}/cli/${page}` })),
          ],
        },
      ],
    },
    {
      text: t.useCases,
      icon: 'i-lucide-lightbulb',
      link: `${prefix}/use-cases/`,
      items: [
        { text: t.overview, link: `${prefix}/use-cases/` },
        { text: t.guiApps, link: `${prefix}/use-cases/run-gui-apps` },
      ],
    },
    {
      text: t.configuration,
      icon: 'i-lucide-sliders-horizontal',
      link: `${prefix}/configuration/`,
      items: [
        { text: t.overview, link: `${prefix}/configuration/` },
        { text: t.components, link: `${prefix}/configuration/components` },
        { text: t.helm, link: `${prefix}/configuration/helm` },
        { text: t.managerConfig, link: `${prefix}/configuration/manager-config` },
        { text: t.runtimeDefinitions, link: `${prefix}/configuration/runtime-definitions` },
        { text: t.rollouts, link: `${prefix}/configuration/rollouts` },
      ],
    },
    {
      text: t.reference,
      icon: 'i-lucide-library',
      link: `${prefix}/reference/`,
      items: [
        { text: t.overview, link: `${prefix}/reference/` },
        {
          text: t.crds,
          icon: 'i-lucide-boxes',
          items: [
            { text: t.overview, link: `${prefix}/reference/crds/` },
            {
              text: t.crdWorkspaces,
              collapsed: true,
              items: [
                { text: 'Workspace', link: `${prefix}/reference/crds/workspace` },
                { text: 'WorkspaceEnvironment', link: `${prefix}/reference/crds/workspace-environment` },
                { text: 'WorkspaceExec', link: `${prefix}/reference/crds/workspace-exec` },
                { text: 'WorkspaceWarmPool', link: `${prefix}/reference/crds/workspace-warm-pool` },
                { text: 'Actor', link: `${prefix}/reference/crds/actor` },
              ],
            },
            {
              text: t.crdRepositories,
              collapsed: true,
              items: [
                { text: 'Repository', link: `${prefix}/reference/crds/repository` },
                { text: 'RepositorySync', link: `${prefix}/reference/crds/repository-sync` },
                { text: 'RepositoryExec', link: `${prefix}/reference/crds/repository-exec` },
                { text: 'Worktree', link: `${prefix}/reference/crds/worktree` },
                { text: 'WorktreeExec', link: `${prefix}/reference/crds/worktree-exec` },
              ],
            },
            {
              text: t.crdDevices,
              collapsed: true,
              items: [
                { text: 'DeviceDefinition', link: `${prefix}/reference/crds/device-definition` },
                { text: 'Device', link: `${prefix}/reference/crds/device` },
                { text: 'DeviceWarmPool', link: `${prefix}/reference/crds/device-warm-pool` },
              ],
            },
            {
              text: t.crdConfigs,
              collapsed: true,
              items: [
                { text: 'Credential', link: `${prefix}/reference/crds/credential` },
                { text: 'AgentCredential', link: `${prefix}/reference/crds/agent-credential` },
                { text: 'RuntimeDefinition', link: `${prefix}/reference/crds/runtime-definition` },
              ],
            },
          ],
        },
        {
          text: t.cliReference,
          icon: 'i-lucide-square-terminal',
          items: [
            { text: t.overview, link: `${prefix}/reference/cli/` },
            { text: 'rcctl', link: `${prefix}/reference/cli/rcctl` },
            { text: 'rc-manager', link: `${prefix}/reference/cli/rc-manager` },
            { text: 'rc-kube', link: `${prefix}/reference/cli/rc-kube` },
          ],
        },
        { text: t.helmValues, link: `${prefix}/reference/helm-values` },
        { text: t.managerConfig, link: `${prefix}/reference/manager-config` },
        { text: t.labels, link: `${prefix}/reference/labels-and-annotations` },
        { text: t.envSpec, link: `${prefix}/reference/envspec` },
      ],
    },
    {
      text: t.developer,
      icon: 'i-lucide-code-xml',
      link: `${prefix}/developer/`,
      items: [
        { text: t.overview, link: `${prefix}/developer/` },
        { text: t.contributing, link: `${prefix}/developer/contributing` },
        { text: t.projectStructure, link: `${prefix}/developer/project-structure` },
        {
          text: t.testing,
          icon: 'i-lucide-flask-conical',
          items: [
            { text: t.unitTests, link: `${prefix}/developer/testing` },
            { text: t.e2eTests, link: `${prefix}/developer/e2e` },
            { text: t.benchmarks, link: `${prefix}/developer/benchmarks` },
          ],
        },
        {
          text: t.tooling,
          icon: 'i-lucide-wrench',
          items: [
            { text: 'alint', link: `${prefix}/developer/tools/alint` },
            { text: 'cfval', link: `${prefix}/developer/tools/cfval` },
            { text: 'metadatagen', link: `${prefix}/developer/tools/metadatagen` },
            { text: 'reconcilex', link: `${prefix}/developer/tools/reconcilex` },
          ],
        },
      ],
    },
  ]
}

function localeThemeConfig(prefix: string, t: Labels): ThemeConfig {
  return {
    logoLink: `${prefix}/`,
    nav: [
      {
        text: t.docs,
        activeMatch: `^${prefix}/(guide|use-cases|configuration|reference|developer)/`,
        items: [
          { text: t.guide, link: `${prefix}/guide/` },
          { text: t.useCases, link: `${prefix}/use-cases/` },
          { text: t.configuration, link: `${prefix}/configuration/` },
          { text: t.reference, link: `${prefix}/reference/` },
          { text: t.developer, link: `${prefix}/developer/` },
        ],
      },
      { text: t.changelog, link: `${prefix}/changelog` },
      { text: t.releases, link: `${repositoryURL}/releases` },
      {
        text: t.ecosystem,
        items: [
          { text: 'boxide', link: 'https://github.com/boxide/boxide' },
        ],
      },
    ],
    sidebar: sidebar(prefix, t),
    editLink: {
      pattern: `${repositoryURL}/edit/main/docs/content/:path`,
      text: t.editLink,
    },
    homepage: {
      buttons: [
        { text: t.getStarted, link: `${prefix}/guide/quick-start`, primary: true },
        { text: t.deploy, link: `${prefix}/guide/deploy/installation` },
        { text: 'GitHub', link: repositoryURL, target: '_blank' },
      ],
    },
  }
}

export default defineConfig<ThemeConfig>({
  title: 'rc',
  titleTemplate: ':title · rc',
  description: 'Persistent, Kubernetes-native development workspaces and agent sandboxes.',
  cleanUrls: true,
  lastUpdated: true,
  srcDir: 'content',
  // NOTICE: folder pages stay `README.md` so they still read well on GitHub. VitePress only
  // treats `index.md` as a folder page, so the build renames them here, and `repositoryLinks`
  // points links at the rewritten paths.
  rewrites(id) {
    return id.replace(/(^|\/)README\.md$/, '$1index.md')
  },
  // NOTICE: `@proj-airi/vitepress-theme` switches languages by swapping the `/<lang>/` path
  // prefix, so English lives under `/en/` (as on airi.moeru.ai) and `/` redirects there.
  locales: {
    'root': {
      label: 'English',
      lang: 'en',
      themeConfig: localeThemeConfig('/en', en),
    },
    'zh-Hans': {
      label: '简体中文',
      lang: 'zh-Hans',
      link: '/zh-Hans/',
      description: '持久化、Kubernetes 原生的开发 Workspace 与 Agent 沙箱。',
      themeConfig: localeThemeConfig('/zh-Hans', zhHans),
    },
  },
  head: [
    ['link', { rel: 'icon', type: 'image/svg+xml', href: '/favicon.svg' }],
    ['meta', { name: 'theme-color', content: '#0c0c0e' }],
    ['meta', { property: 'og:type', content: 'website' }],
    ['meta', { property: 'og:title', content: 'rc · Persistent Kubernetes workspaces for coding agents' }],
    ['meta', { property: 'og:description', content: 'Persistent, Kubernetes-native development workspaces and agent sandboxes.' }],
  ],
  markdown: {
    ...themeMarkdown,
    config(md) {
      themeMarkdown.config?.(md)
      md.use(repositoryLinks, {
        srcDir,
        repositoryRoot,
        blobBaseURL: `${repositoryURL}/blob/main`,
      })
      md.use(mermaidFences)
      md.use(glossaryTags)
      md.use(tableFrames)
    },
  },
  transformPageData,
  themeConfig: {
    logo: {
      light: '/rc-light.svg',
      dark: '/rc.svg',
      alt: 'rc',
    },
    // The logo already spells the name.
    siteTitle: false,
    // NOTICE: the theme's outline lists h2 and h3 (`page.headers`) but tracks the active link
    // only for the levels set here, so both levels are listed to keep the two in step.
    outline: { level: [2, 3] },
    socialLinks: [
      { icon: 'github', link: repositoryURL },
    ],
    search: {
      provider: 'local',
    },
    community: {
      github: repositoryURL,
    },
  },
  vite: {
    plugins: [
      unocss(),
      // LXGW 975 Yuan for the Chinese text, cut down to the characters the site uses.
      cjkFont(),
      themeVitePlugins({
        gitChangelog: {
          repoURL: () => repositoryURL,
          include: ['docs/content/**/*.md'],
          cwd: repositoryRoot,
        },
      }),
    ],
  },
})
