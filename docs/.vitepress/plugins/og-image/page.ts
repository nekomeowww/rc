import type { Locale } from '../../components/glossary/types.ts'

import { termsByComponent } from '../../components/glossary/index.ts'

/**
 * Labels of the folders a page sits in, outermost first, for the card's breadcrumb:
 * `guide/cli/worktree` gives `['Guide', 'CLI']`. Folders without a label are left out.
 */
export function trailOf(path: string, folders: Record<string, string>): string[] {
  const parts = path.split('/').slice(0, -1)
  return parts.flatMap((_, index) => folders[parts.slice(0, index + 1).join('/')] ?? [])
}

const glossaryTag = /<((?:Rc|Kubernetes|Tech)\w*)\b[^>]*?(?:\/>|>(.*?)<\/\1>)/g

/**
 * Plain text of the first paragraph of a Markdown page: the description of a page without a
 * `description` in its frontmatter. Glossary tags become their term names in `locale`, links
 * their text, and other tags and inline marks are dropped. Returns `''` when the page has no
 * paragraph before its first fence or table.
 */
export function describePage(markdown: string, locale: Locale): string {
  const body = markdown
    .replace(/^---\n[\s\S]*?\n---\n/, '')
    // Vue blocks of a page (`<script setup>`, `<style>`) hold code, not prose.
    .replace(/^<(script|style)\b[^>]*>[\s\S]*?^<\/\1>/gm, '')
  const lines: string[] = []
  for (const line of body.split('\n')) {
    const text = line.trim()
    if (!text) {
      if (lines.length)
        break
      continue
    }
    // Headings, anchors, components, admonitions, and lists come before or between paragraphs.
    if (/^(?:#|<(?!(?:Rc|Kubernetes|Tech))|>|[-*+] |\d+\. |:::|\[!)/.test(text)) {
      if (lines.length)
        break
      continue
    }
    if (/^(?:```|~~~|\|)/.test(text))
      break
    lines.push(text)
  }

  return lines.join(' ')
    .replace(glossaryTag, (_, component: string, slot?: string) => slot ?? termsByComponent.get(component)?.name[locale] ?? '')
    .replace(/<[^>]+>/g, '')
    .replace(/!?\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/`([^`]*)`/g, '$1')
    .replace(/(\*\*|__|\*|_)(\S(?:.*?\S)?)\1/g, '$2')
    .replace(/\s+/g, ' ')
    .trim()
}
