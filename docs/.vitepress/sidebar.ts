import type { SidebarItem } from '@proj-airi/vitepress-theme'

import { existsSync, readdirSync, readFileSync } from 'node:fs'
import { dirname, join, posix } from 'node:path'

import { parse } from 'yaml'

/**
 * The `_sidebar.yaml` of a content folder. Every field is optional.
 *
 * Folders under `content/<structure locale>/` hold the files; the other locales mirror the
 * same pages, so the options are locale-neutral and their labels come from
 * `locales/<locale>/sidebar.yaml`.
 */
export interface FolderOptions {
  /** UnoCSS icon class shown before the folder label, such as `i-lucide-book-open`. */
  icon?: string
  /** Makes the group collapsible and starts it collapsed. */
  collapsed?: boolean
  /**
   * Child names in sidebar order: a page file name without `.md` (`README` for the folder
   * page) or a subfolder name. Children left out follow in alphabetical order, after
   * `README`.
   */
  order?: string[]
  /** Badge keys per child page, rendered as pills after the label. */
  badges?: Record<string, string[]>
}

/** Sidebar labels of one locale, read from `locales/<locale>/sidebar.yaml`. */
export interface SidebarLabels {
  /** Label of a folder's `README.md` page. */
  overview: string
  /** Label per badge key used in `FolderOptions.badges`. */
  badges: Record<string, string>
  /** Label per folder, by its path under the locale root (`guide/get-started`). */
  folders: Record<string, string>
  /**
   * Label per page whose sidebar label differs from its first heading (or from `overview`
   * for a `README.md`), by its path under the locale root without `.md`.
   */
  pages: Record<string, string>
}

export interface SidebarOptions {
  /** The content root holding one folder per locale (`docs/content`). */
  contentDir: string
  /** The locale whose folders and `_sidebar.yaml` files define the tree. */
  structureLocale: string
  /** The locale the labels and links are built for. */
  locale: string
  /** URL prefix of the locale (`/en`). */
  prefix: string
  labels: SidebarLabels
}

const optionsFile = '_sidebar.yaml'
const folderPage = 'README'

/**
 * Builds the sidebar of one locale from the content folders.
 *
 * Each folder at the locale root is a section tab; below it, a folder is a group and a page
 * is a link. A folder that only holds `README.md` is a link to it. The function throws when a
 * page is missing from the locale, a label is missing, or `order` names a missing child, so
 * the site does not build with a broken sidebar.
 */
export function buildSidebar(options: SidebarOptions): SidebarItem[] {
  const root = readFolderOptions(options, '')

  return sortChildren(listChildren(options, ''), root)
    .filter(child => child.isFolder)
    .map(({ name }) => {
      const folder = readFolderOptions(options, name)

      return {
        text: folderLabel(options, name),
        icon: folder.icon,
        // NOTICE: the theme highlights a tab for the pages under its `link` and opens the
        // first page of `items` when the tab is clicked, so the link only names the folder.
        link: `${options.prefix}/${name}/`,
        items: folderItems(options, name, folder),
      }
    })
}

/** The URL of the first page of a sidebar section, which its tab opens. */
export function firstLink(section: SidebarItem): string | undefined {
  for (const item of section.items ?? []) {
    const link = item.items ? firstLink(item) : item.link
    if (link)
      return link
  }

  return section.link
}

interface Child {
  name: string
  isFolder: boolean
}

function listChildren(options: SidebarOptions, folder: string): Child[] {
  const dir = join(options.contentDir, options.structureLocale, folder)

  return readdirSync(dir, { withFileTypes: true })
    .filter(entry => entry.isDirectory() || (entry.name.endsWith('.md') && folder !== ''))
    .map(entry => ({
      name: entry.isDirectory() ? entry.name : entry.name.slice(0, -'.md'.length),
      isFolder: entry.isDirectory(),
    }))
}

function sortChildren(children: Child[], folder: FolderOptions): Child[] {
  const order = folder.order ?? []
  const missing = order.filter(name => !children.some(child => child.name === name))
  if (missing.length > 0)
    throw new Error(`${optionsFile} orders children that do not exist: ${missing.join(', ')}`)

  const rank = (child: Child) => {
    const index = order.indexOf(child.name)
    if (index >= 0)
      return index

    return order.length + (child.name === folderPage ? 0 : 1)
  }

  return [...children].sort((a, b) => rank(a) - rank(b) || a.name.localeCompare(b.name))
}

function folderItems(options: SidebarOptions, folder: string, folderOptions: FolderOptions): SidebarItem[] {
  return sortChildren(listChildren(options, folder), folderOptions).map(({ name, isFolder }) => {
    const path = posix.join(folder, name)
    if (!isFolder)
      return pageItem(options, path, folderOptions.badges?.[name] ?? [])

    const children = listChildren(options, path)
    if (children.length === 1 && children[0].name === folderPage)
      return { text: folderLabel(options, path), link: pageLink(options, posix.join(path, folderPage)) }

    const subfolder = readFolderOptions(options, path)

    return {
      text: folderLabel(options, path),
      icon: subfolder.icon,
      collapsed: subfolder.collapsed,
      items: folderItems(options, path, subfolder),
    }
  })
}

function pageItem(options: SidebarOptions, path: string, badgeKeys: string[]): SidebarItem {
  const text = options.labels.pages[path]
    ?? (posix.basename(path) === folderPage ? options.labels.overview : readTitle(options, path))

  return {
    text: text + renderBadges(options, path, badgeKeys),
    link: pageLink(options, path),
  }
}

function pageLink(options: SidebarOptions, path: string): string {
  return posix.basename(path) === folderPage
    ? `${options.prefix}/${posix.dirname(path)}/`
    : `${options.prefix}/${path}`
}

function folderLabel(options: SidebarOptions, folder: string): string {
  const label = options.labels.folders[folder]
  if (label == null)
    throw new Error(`locales/${options.locale}/sidebar.yaml has no folders.${folder} label`)

  return label
}

/** A row of small pills after a sidebar label; the theme renders sidebar text as HTML. */
function renderBadges(options: SidebarOptions, path: string, keys: string[]): string {
  if (keys.length === 0)
    return ''

  const labels = keys.map((key) => {
    const label = options.labels.badges[key]
    if (label == null)
      throw new Error(`locales/${options.locale}/sidebar.yaml has no badges.${key} label (used by ${path})`)

    return `<span class="rc-sidebar-badge">${label}</span>`
  })

  return `<span class="rc-sidebar-badges">${labels.join('')}</span>`
}

function readFolderOptions(options: SidebarOptions, folder: string): FolderOptions {
  const file = join(options.contentDir, options.structureLocale, folder, optionsFile)

  return existsSync(file) ? (parse(readFileSync(file, 'utf8')) ?? {}) : {}
}

const includePattern = /<!--\s*@include:\s*(\S+?)\s*-->/

/**
 * The first `#` heading of a page in the locale, without its `{#anchor}` and code backticks.
 * A page without a heading of its own, such as a translated page that includes the
 * generated English one, takes the heading of the file it includes.
 */
function readTitle(options: SidebarOptions, path: string): string {
  const file = join(options.contentDir, options.locale, `${path}.md`)
  if (!existsSync(file))
    throw new Error(`${options.locale} has no page ${path}.md, which ${options.structureLocale} has`)

  const title = readHeading(file)
  if (title == null)
    throw new Error(`${file} has no # heading for its sidebar label`)

  return title
}

function readHeading(file: string): string | undefined {
  const text = readFileSync(file, 'utf8')
  let inFence = false

  for (const line of text.split('\n')) {
    if (/^\s*(```|~~~)/.test(line))
      inFence = !inFence
    if (!inFence && line.startsWith('# '))
      return line.slice(2).replace(/\s*\{#[^}]*\}\s*$/, '').replaceAll('`', '').trim()
  }

  const include = text.match(includePattern)

  return include ? readHeading(join(dirname(file), include[1])) : undefined
}
