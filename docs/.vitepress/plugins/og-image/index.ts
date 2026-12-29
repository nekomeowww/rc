// After `@nolebase/vitepress-plugin-og-image`, rendered with Takumi over a capture of the landing scene.
// Source: https://github.com/nolebase/integrations/blob/e7a81af023191b778e3175d8a983c499bfb22da2/packages/vitepress-plugin-og-image/src/vitepress/index.ts

import type { HeadConfig, SiteConfig, TransformContext } from 'vitepress'

import type { Locale } from '../../components/glossary/types.ts'
import type { Card } from './card.ts'

import { readFileSync } from 'node:fs'
import { mkdir, readFile, writeFile } from 'node:fs/promises'
import { dirname, join } from 'node:path'

import { parse } from 'yaml'

import { cardHeight, cardWidth, createCardRenderer } from './card.ts'
import { focusOf } from './focus.ts'
import { describePage, trailOf } from './page.ts'

export interface OgImageOptions {
  /**
   * Full URL the site is served from, such as `https://docs.example.com`. Crawlers of chat
   * apps and social sites accept only an absolute `og:image`, so without it the cards are
   * still rendered but the pages do not point at them.
   *
   * NOTICE: like the nolebase plugin, this must be a stable host. A preview deployment URL
   * changes per build, so preview builds leave it unset.
   */
  siteURL?: string
  /** The `content/` folder. */
  srcDir: string
}

interface SidebarFolders {
  folders: Record<string, string>
}

interface HomeHero {
  kicker?: string
  title?: string
  accent?: string
  tagline?: string
}

/** Where the card of a page lives under the output folder: `og/en/guide/cli/worktree.jpg`. */
const cardPath = (relativePath: string) => `og/${relativePath.replace(/\.md$/, '.jpg')}`

/**
 * Per-page OpenGraph cards. `transformHead` works out each page's card and its meta tags;
 * `buildEnd` renders the cards it collected into `og/` of the output folder.
 */
export function ogImage(options: OgImageOptions) {
  const siteURL = options.siteURL?.replace(/\/+$/, '')
  const cards = new Map<string, Card>()
  const folders = new Map<Locale, Record<string, string>>()

  const foldersOf = (locale: Locale) => {
    if (!folders.has(locale)) {
      const file = new URL(`../../locales/${locale}/sidebar.yaml`, import.meta.url)
      folders.set(locale, (parse(readFileSync(file, 'utf8')) as SidebarFolders).folders)
    }
    return folders.get(locale)!
  }

  async function cardOf({ pageData }: TransformContext): Promise<Card | undefined> {
    const [locale, ...rest] = pageData.relativePath.replace(/\.md$/, '').split('/')
    if (locale !== 'en' && locale !== 'zh-Hans')
      return undefined
    const path = rest.join('/')
    const frontmatter = pageData.frontmatter

    if (frontmatter.layout === 'home') {
      const hero = (frontmatter.hero ?? {}) as HomeHero
      return {
        trail: hero.kicker ? [hero.kicker] : [],
        title: [hero.title, hero.accent].filter(Boolean).join(' '),
        description: hero.tagline ?? '',
        focus: 'none',
      }
    }
    if (!pageData.title)
      return undefined

    const markdown = await readFile(join(options.srcDir, pageData.filePath), 'utf8')
    return {
      trail: trailOf(path, foldersOf(locale)),
      title: pageData.title,
      description: (frontmatter.description as string | undefined) ?? describePage(markdown, locale),
      focus: focusOf(path),
    }
  }

  return {
    async transformHead(context: TransformContext): Promise<HeadConfig[]> {
      const card = await cardOf(context)
      if (!card)
        return []
      cards.set(context.pageData.relativePath, card)

      const head: HeadConfig[] = [
        ['meta', { property: 'og:title', content: context.pageData.title || card.title }],
        ['meta', { name: 'twitter:card', content: 'summary_large_image' }],
      ]
      if (card.description)
        head.push(['meta', { property: 'og:description', content: card.description }])
      if (siteURL) {
        const image = `${siteURL}/${cardPath(context.pageData.relativePath)}`
        head.push(
          ['meta', { property: 'og:image', content: image }],
          ['meta', { property: 'og:image:width', content: String(cardWidth) }],
          ['meta', { property: 'og:image:height', content: String(cardHeight) }],
          ['meta', { name: 'twitter:image', content: image }],
        )
      }
      return head
    },

    async buildEnd(siteConfig: SiteConfig) {
      const renderCard = await createCardRenderer()
      const queue = [...cards]
      const started = performance.now()
      // Takumi renders on its own threads; a few cards at a time keeps them busy without piling up buffers.
      await Promise.all(Array.from({ length: 4 }, async () => {
        for (let next = queue.shift(); next; next = queue.shift()) {
          const [relativePath, card] = next
          const file = join(siteConfig.outDir, cardPath(relativePath))
          await mkdir(dirname(file), { recursive: true })
          await writeFile(file, await renderCard(card))
        }
      }))
      const seconds = ((performance.now() - started) / 1000).toFixed(1)
      console.info(`[og-image] Rendered ${cards.size} cards in ${seconds}s${siteURL ? '' : ' (DOCS_SITE_URL is unset, so pages do not link them)'}`)
    },
  }
}
