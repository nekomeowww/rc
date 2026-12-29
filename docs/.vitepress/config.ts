import type { ThemeConfig } from '@proj-airi/vitepress-theme'

import type { SidebarLabels } from './sidebar.ts'

import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'

import unocss from 'unocss/vite'

import { themeMarkdownOptions, themeVitePlugins, transformPageData } from '@proj-airi/vitepress-theme/node'
import { defineConfig } from 'vitepress'
import { parse } from 'yaml'

import { mermaidFences } from './markdown/mermaid.ts'
import { repositoryLinks } from './markdown/repository-links.ts'
import { glossaryTags } from './markdown/glossary.ts'
import { tableFrames } from './markdown/tables.ts'
import { cjkFont } from './plugins/cjk-font.ts'
import { ogImage } from './plugins/og-image/index.ts'
import { buildSidebar, firstLink } from './sidebar.ts'

const repositoryURL = 'https://github.com/nekomeowww/rc'
const repositoryRoot = fileURLToPath(new URL('../../', import.meta.url))
const srcDir = fileURLToPath(new URL('../content/', import.meta.url))

const themeMarkdown = themeMarkdownOptions()

// A card per page, linked from its `og:image` only when the build knows where the site is served.
const og = ogImage({ siteURL: process.env.DOCS_SITE_URL, srcDir })

/** Navigation bar, edit link, and homepage button labels of one locale. */
interface SiteLabels {
  docs: string
  changelog: string
  releases: string
  ecosystem: string
  editLink: string
  getStarted: string
  deploy: string
}

function readLocaleFile<T>(locale: string, area: string): T {
  return parse(readFileSync(new URL(`./locales/${locale}/${area}.yaml`, import.meta.url), 'utf8')) as T
}

/**
 * Theme config of one locale. The sidebar is built from the folders of `content/en` (see
 * `sidebar.ts`); each top-level folder is one tab of the theme's section bar.
 */
function localeThemeConfig(locale: string, prefix: string): ThemeConfig {
  const t = readLocaleFile<SiteLabels>(locale, 'site')
  const sidebar = buildSidebar({
    contentDir: srcDir,
    structureLocale: 'en',
    locale,
    prefix,
    labels: readLocaleFile<SidebarLabels>(locale, 'sidebar'),
  })
  const sections = sidebar.map(section => section.link!.slice(prefix.length + 1, -1))

  return {
    logoLink: `${prefix}/`,
    nav: [
      {
        text: t.docs,
        activeMatch: `^${prefix}/(${sections.join('|')})/`,
        items: sidebar.map(section => ({ text: section.text!, link: firstLink(section)! })),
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
    sidebar,
    editLink: {
      pattern: `${repositoryURL}/edit/main/docs/content/:path`,
      text: t.editLink,
    },
    homepage: {
      buttons: [
        { text: t.getStarted, link: `${prefix}/guide/get-started/quick-start`, primary: true },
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
      themeConfig: localeThemeConfig('en', '/en'),
    },
    'zh-Hans': {
      label: '简体中文',
      lang: 'zh-Hans',
      link: '/zh-Hans/',
      description: '持久化、Kubernetes 原生的开发 Workspace 与 Agent 沙箱。',
      themeConfig: localeThemeConfig('zh-Hans', '/zh-Hans'),
    },
  },
  head: [
    ['link', { rel: 'icon', type: 'image/svg+xml', href: '/favicon.svg' }],
    ['meta', { name: 'theme-color', content: '#0c0c0e' }],
    ['meta', { property: 'og:type', content: 'website' }],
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
  transformHead: og.transformHead,
  buildEnd: og.buildEnd,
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
