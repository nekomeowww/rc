import type { GlossaryTerm, Locale, Localized, TermKind, TermLink, TermTone } from './types'

import { kubernetesTerms } from './terms/kubernetes'
import { rcTerms } from './terms/rc'
import { techTerms } from './terms/tech'
import { familyTones } from './types'

export type * from './types'

/*
 * The glossary of the docs site. Each term is a global component in Markdown
 * (`<RcRepository />`, `<KubernetesPVC />`, `<TechPyTorch />`, see `./register.ts`), and
 * Mermaid nodes that name a term get its details (`./mermaid.ts`).
 *
 * Sources of the rc entries: `docs/TERMS_AND_CONCEPTS.md`, the Concepts page data
 * (`content/{en,zh-Hans}/guide/concepts.md`), the Components page data
 * (`content/{en,zh-Hans}/guide/components/README.md`), `configuration/components.md`, and
 * the CRD pages under `reference/crds/`. Summaries restate those pages; they make no claim
 * that the pages do not make. Kubernetes summaries restate the linked kubernetes.io page,
 * and technology summaries say only what the technology is and what rc uses it for, as the
 * linked guide page says.
 */
export const glossary: GlossaryTerm[] = [
  ...rcTerms,
  ...kubernetesTerms,
  ...techTerms,
]

/** Lowercases and collapses whitespace, so lookups ignore case and spacing. */
export function normalizeTermName(name: string): string {
  return name.replace(/[`"']/g, '').replace(/\s+/g, ' ').trim().toLowerCase()
}

let index: Map<string, GlossaryTerm> | undefined

function buildIndex(): Map<string, GlossaryTerm> {
  const map = new Map<string, GlossaryTerm>()
  const add = (key: string, term: GlossaryTerm) => {
    const normalized = normalizeTermName(key)
    const existing = map.get(normalized)
    if (existing && existing !== term)
      throw new Error(`glossary: "${key}" names both "${existing.id}" and "${term.id}"`)
    map.set(normalized, term)
  }
  for (const term of glossary) {
    add(term.id, term)
    add(term.component, term)
    for (const locale of ['en', 'zh-Hans'] as const) {
      add(term.name[locale], term)
      for (const alias of term.aliases?.[locale] ?? [])
        add(alias, term)
    }
  }
  return map
}

/** The term each global component writes, by component name. */
export const termsByComponent: ReadonlyMap<string, GlossaryTerm> = new Map(glossary.map(term => [term.component, term]))

/** Finds a term by id, name, or alias in any locale, ignoring case. */
export function findTerm(name: string): GlossaryTerm | undefined {
  index ??= buildIndex()
  return index.get(normalizeTermName(name))
}

/** The tone a chip of the term uses. */
export function termTone(term: GlossaryTerm): TermTone {
  if (term.kind === 'kubernetes')
    return 'kubernetes'
  if (term.kind === 'tech')
    return 'tech'
  return term.tone ?? (term.family ? familyTones[term.family] : 'workspace')
}

/** The link target of the term for one locale, before it is resolved to a URL. */
export function localizeTermLink(link: TermLink, locale: Locale): string {
  return typeof link === 'string' ? link : link[locale]
}

/**
 * The page a chip links to: a page on this site first (the concept, then the guide, then
 * the reference), so readers stay in the docs, and an upstream page only when the site has
 * none.
 */
export function primaryTermLink(term: GlossaryTerm): TermLink | undefined {
  const candidates = [term.links.concept, term.links.guide, term.links.reference].filter((link): link is TermLink => !!link)
  return candidates.find(link => typeof link === 'string' && !/^[a-z][a-z\d+.-]*:/i.test(link)) ?? candidates[0]
}

/** Words that chips and diagram popovers show around the glossary data. */
export const glossaryLabels: Localized<{
  concept: string
  guide: string
  reference: string
  kinds: Record<TermKind, string>
  proposed: string
  close: string
}> = {
  'en': {
    concept: 'Concept',
    guide: 'Guide',
    reference: 'Reference',
    kinds: { rc: 'rc term', kubernetes: 'Kubernetes', tech: 'Technology' },
    proposed: 'Proposed',
    close: 'Close',
  },
  'zh-Hans': {
    concept: '概念',
    guide: '指南',
    reference: '参考',
    kinds: { rc: 'rc 术语', kubernetes: 'Kubernetes', tech: '技术' },
    proposed: '提议',
    close: '关闭',
  },
}
