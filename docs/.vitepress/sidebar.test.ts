import type { SidebarLabels, SidebarOptions } from './sidebar'

import { existsSync, globSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'

import { parse } from 'yaml'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import { buildSidebar, firstLink } from './sidebar'

const contentDir = fileURLToPath(new URL('../content/', import.meta.url))
const locales = ['en', 'zh-Hans']

function readLabels(locale: string): SidebarLabels {
  return parse(readFileSync(new URL(`./locales/${locale}/sidebar.yaml`, import.meta.url), 'utf8'))
}

function collectInternalLinks(value: unknown): string[] {
  if (Array.isArray(value))
    return value.flatMap(collectInternalLinks)
  if (value == null || typeof value !== 'object')
    return []

  const links: string[] = []
  for (const [key, child] of Object.entries(value)) {
    if (key === 'link' && typeof child === 'string' && child.startsWith('/'))
      links.push(child)
    else
      links.push(...collectInternalLinks(child))
  }

  return links
}

function hasContentPage(url: string): boolean {
  const path = url.split('#')[0].replace(/^\//, '')
  if (path.endsWith('/'))
    return existsSync(join(contentDir, `${path}README.md`)) || existsSync(join(contentDir, `${path}index.md`))

  return existsSync(join(contentDir, `${path}.md`))
    || existsSync(join(contentDir, path, 'README.md'))
    || existsSync(join(contentDir, path, 'index.md'))
}

describe('buildSidebar', () => {
  let root: string

  const labels: SidebarLabels = {
    overview: 'Overview',
    badges: { beta: 'Beta' },
    folders: { guide: 'Guide', 'guide/deploy': 'Deploy', 'guide/solo': 'Solo' },
    pages: { 'guide/deploy/README': 'Deployment Guide' },
  }

  function write(path: string, text: string) {
    const file = join(root, path)
    mkdirSync(dirname(file), { recursive: true })
    writeFileSync(file, text)
  }

  function options(overrides: Partial<SidebarOptions> = {}): SidebarOptions {
    return { contentDir: root, structureLocale: 'en', locale: 'en', prefix: '/en', labels, ...overrides }
  }

  beforeEach(() => {
    root = mkdtempSync(join(tmpdir(), 'rc-sidebar-'))
    write('en/index.md', '# Home\n')
    write('en/guide/_sidebar.yaml', 'icon: i-lucide-book-open\norder:\n  - quick-start\n  - deploy\n')
    write('en/guide/README.md', '# Guide\n')
    write('en/guide/quick-start.md', '---\ntitle: x\n---\n\n```md\n# Not a heading\n```\n\n# Quick `start` {#quick}\n')
    write('en/guide/apis.md', '# APIs\n')
    write('en/guide/deploy/_sidebar.yaml', 'collapsed: true\nbadges:\n  kata:\n    - beta\n')
    write('en/guide/deploy/README.md', '# Deploy\n')
    write('en/guide/deploy/kata.md', '# Kata\n')
    write('en/guide/solo/README.md', '# Solo\n')
    write('zh-Hans/guide/README.md', '<!--@include: ../../en/guide/README.md-->\n')
  })

  afterEach(() => {
    rmSync(root, { recursive: true, force: true })
  })

  it('turns each folder at the locale root into a tab and skips root pages', () => {
    const [guide, ...rest] = buildSidebar(options())

    expect(rest).toEqual([])
    expect(guide).toMatchObject({ text: 'Guide', icon: 'i-lucide-book-open', link: '/en/guide/' })
  })

  it('lists ordered children first, then README, then the rest alphabetically', () => {
    const [guide] = buildSidebar(options())

    expect(guide.items!.map(item => item.text)).toEqual(['Quick start', 'Deploy', 'Overview', 'APIs', 'Solo'])
  })

  it('labels a page by its first heading outside code fences', () => {
    const [guide] = buildSidebar(options())

    expect(guide.items![0]).toEqual({ text: 'Quick start', link: '/en/guide/quick-start' })
  })

  it('applies folder options, page label overrides, and badges', () => {
    const [guide] = buildSidebar(options())

    expect(guide.items![1]).toEqual({
      text: 'Deploy',
      icon: undefined,
      collapsed: true,
      items: [
        { text: 'Deployment Guide', link: '/en/guide/deploy/' },
        {
          text: 'Kata<span class="rc-sidebar-badges"><span class="rc-sidebar-badge">Beta</span></span>',
          link: '/en/guide/deploy/kata',
        },
      ],
    })
  })

  it('links a folder that only holds README.md as one page', () => {
    const [guide] = buildSidebar(options())

    expect(guide.items![4]).toEqual({ text: 'Solo', link: '/en/guide/solo/' })
  })

  it('reads the heading of an included page when a page has none', () => {
    rmSync(join(root, 'en/guide/quick-start.md'))
    write('en/guide/_sidebar.yaml', 'order:\n  - deploy\n')
    write('zh-Hans/guide/apis.md', '<!--@include: ../../en/guide/apis.md-->\n')
    write('zh-Hans/guide/deploy/kata.md', '# Kata 容器\n')
    write('zh-Hans/guide/deploy/README.md', '# 部署\n')
    write('zh-Hans/guide/solo/README.md', '# 单页\n')

    const [guide] = buildSidebar(options({ locale: 'zh-Hans', prefix: '/zh-Hans' }))

    expect(guide.items!.find(item => item.link === '/zh-Hans/guide/apis')?.text).toBe('APIs')
  })

  it('throws when order names a missing child', () => {
    write('en/guide/_sidebar.yaml', 'order:\n  - missing\n')

    expect(() => buildSidebar(options())).toThrow('missing')
  })

  it('throws when a folder has no label', () => {
    expect(() => buildSidebar(options({ labels: { ...labels, folders: { guide: 'Guide' } } }))).toThrow('folders.guide/deploy')
  })

  it('throws when the locale lacks a page of the structure locale', () => {
    expect(() => buildSidebar(options({ locale: 'zh-Hans', prefix: '/zh-Hans' }))).toThrow('zh-Hans has no page guide/quick-start.md')
  })
})

describe('firstLink', () => {
  it('finds the first page link in nested groups', () => {
    expect(firstLink({ link: '/en/guide/', items: [{ text: 'Start', items: [{ text: 'A', link: '/en/guide/a' }] }] })).toBe('/en/guide/a')
  })
})

describe('docs content', () => {
  it('has the same pages in every locale', () => {
    const pages = (locale: string) => globSync('**/*.md', { cwd: join(contentDir, locale) }).sort()
    for (const locale of locales.slice(1))
      expect(pages(locale), locale).toEqual(pages(locales[0]))
  })

  it.each(locales)('builds the %s sidebar', (locale) => {
    const sidebar = buildSidebar({ contentDir, structureLocale: 'en', locale, prefix: `/${locale}`, labels: readLabels(locale) })

    expect(sidebar.length).toBeGreaterThan(0)
  })

  it.each(locales)('has no %s sidebar label for a missing page or folder', (locale) => {
    const labels = readLabels(locale)
    const stale = [
      ...Object.keys(labels.pages).filter(path => !existsSync(join(contentDir, locale, `${path}.md`))),
      ...Object.keys(labels.folders).filter(path => !existsSync(join(contentDir, locale, path))),
    ]

    expect(stale).toEqual([])
  })

  it.each(locales)('points every %s home page link at an existing page', (locale) => {
    const text = readFileSync(join(contentDir, locale, 'index.md'), 'utf8')
    const match = text.match(/^---\r?\n([\s\S]*?)\r?\n---(?:\r?\n|$)/)
    const links = collectInternalLinks(parse(match?.[1] ?? ''))

    expect(links.length).toBeGreaterThan(0)
    expect(links.filter(link => !hasContentPage(link))).toEqual([])
  })
})
