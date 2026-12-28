import type { GlossaryTerm, Locale, TermLink } from '.'

import { localizeTermLink } from '.'
import { isExternalLink, resolveLink } from '../shared/resolveLink'

/** The docs locale of a page, from its source path (`en/...` or `zh-Hans/...`). */
export function pageLocale(relativePath: string): Locale {
  return relativePath.startsWith('zh-Hans/') ? 'zh-Hans' : 'en'
}

/**
 * Turns a glossary link into the URL of the page in the current locale. A glossary path is
 * relative to the locale root, so it resolves as if from a page at the site root.
 */
export function resolveTermLink(link: TermLink, relativePath: string): string {
  const locale = pageLocale(relativePath)
  const target = localizeTermLink(link, locale)
  if (isExternalLink(target))
    return target
  return resolveLink(`${locale}/${target}`, 'index.md')
}

export interface ResolvedTermLink {
  kind: 'concept' | 'guide' | 'reference'
  href: string
  external: boolean
}

/** The concept, guide, and reference links of a term, resolved for the current page. */
export function resolveTermLinks(term: GlossaryTerm, relativePath: string): ResolvedTermLink[] {
  return (['concept', 'guide', 'reference'] as const).flatMap((kind) => {
    const link = term.links[kind]
    if (!link)
      return []
    const href = resolveTermLink(link, relativePath)
    return [{ kind, href, external: isExternalLink(href) }]
  })
}
