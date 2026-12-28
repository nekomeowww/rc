import type { GlossaryTerm, Localized, TermFamily, TermKind } from './types'

/**
 * A glossary entry as the term files write it. It leaves out what its group sets
 * (`kind`, `family`, a shared `icon`) and takes shorter forms of the localized fields:
 *
 * - `name`: a string when the term keeps its English name in every locale.
 * - `aliases`: only the locales that have aliases; the others get none.
 */
export interface TermEntry extends Omit<GlossaryTerm, 'kind' | 'family' | 'name' | 'aliases' | 'icon'> {
  name: string | Localized<string>
  aliases?: Partial<Localized<string[]>>
  /** Required unless the group sets one. */
  icon?: string
}

/** What every entry of a group shares. */
export interface TermGroup {
  kind: TermKind
  /** The family of every rc term in the group. */
  family?: TermFamily
  /** The icon of entries that name none, such as the Kubernetes logo. */
  icon?: string
}

/**
 * Expands the entries of one group into glossary terms. Throws when an entry has no icon
 * and the group sets none, so a missing icon fails when the glossary loads.
 */
export function defineTerms(group: TermGroup, entries: TermEntry[]): GlossaryTerm[] {
  return entries.map(({ name, aliases, icon, ...entry }) => {
    const termIcon = icon ?? group.icon
    if (!termIcon)
      throw new Error(`glossary: "${entry.id}" has no icon`)

    return {
      ...entry,
      kind: group.kind,
      ...(group.family ? { family: group.family } : {}),
      name: typeof name === 'string' ? { 'en': name, 'zh-Hans': name } : name,
      ...(aliases ? { aliases: { 'en': aliases.en ?? [], 'zh-Hans': aliases['zh-Hans'] ?? [] } } : {}),
      icon: termIcon,
    }
  })
}
