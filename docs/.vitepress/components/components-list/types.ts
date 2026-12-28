import type { GlossaryTerm } from '../glossary'

import { findTerm, termTone } from '../glossary'
import { toneVarsClass } from '../glossary/tones'

/** What kind of code a component is. The page gives the label of each kind. */
export type ComponentKind = 'binary' | 'package' | 'module' | 'integration'

export interface ComponentLink {
  text: string
  /** A relative Markdown path (resolved like a Markdown link), a site path, or a URL. */
  link: string
}

export interface ComponentItem {
  icon: string
  /** Descriptive words of the title, such as `Pod supervisor`. */
  name: string
  /**
   * The program or package name that ends the title, such as `rc-kube`. It renders as a
   * coloured mono token after `name`. Leave it out when the name is the program itself.
   */
  code?: string
  /** One line: the job of the component. Words in backticks render as inline code. */
  role: string
  kind: ComponentKind
  /** Repository path of the code, such as `cmd/rc-kube` or `pkg/blockdev`. */
  path: string
  /** What it does, in a few sentences. Words in backticks render as inline code. */
  does: string
  /** What talks to it, and what it talks to. Words in backticks render as inline code. */
  talks: string
  links: ComponentLink[]
}

/** The components that run in one place, such as the control plane. */
export interface ComponentGroup {
  /** Anchor id of the group. */
  id: string
  title: string
  /** Short line under the heading. Words in backticks render as inline code. */
  hint: string
  icon: string
  items: ComponentItem[]
}

/** All visible text that is not data, so the component stays locale-neutral. */
export interface ComponentGridLabels {
  kinds: Record<ComponentKind, string>
  does: string
  talks: string
  readMore: string
  source: string
  close: string
  /** Screen reader text on each card button, before the component name. */
  open: string
}

/** The full title of a component: its descriptive words and its program name. */
export function componentTitle(item: ComponentItem): string {
  return item.code ? `${item.name} ${item.code}` : item.name
}

/** Splits text on backticks so that odd segments render as `<code>`. */
export function splitCode(text: string) {
  return text.split('`').map((part, index) => ({ part, code: index % 2 === 1 }))
}

/**
 * Tones of the groups, in order. A group's heading paints with it, and so does a card whose
 * component is not an rc glossary term (`itemToneClass`).
 */
export const groupTones = ['violet', 'teal', 'sky', 'amber'] as const

export type GroupTone = typeof groupTones[number]

/*
 * The classes that set `--rc-tone` and `--rc-tone-text` for each group tone. NOTICE: written
 * out in full, because UnoCSS finds class names in the source text, and the build only scans
 * plain `.ts` modules that carry the `@unocss-include` marker below.
 */
// @unocss-include
const groupToneClasses: Record<GroupTone, string> = {
  violet: '[--rc-tone:#8b5cf6] [--rc-tone-text:#6d28d9] dark:[--rc-tone-text:#c4b5fd]',
  teal: '[--rc-tone:#14b8a6] [--rc-tone-text:#0f766e] dark:[--rc-tone-text:#5eead4]',
  sky: '[--rc-tone:#0ea5e9] [--rc-tone-text:#0369a1] dark:[--rc-tone-text:#7dd3fc]',
  amber: '[--rc-tone:#f59e0b] [--rc-tone-text:#b45309] dark:[--rc-tone-text:#fcd34d]',
}

/** The tone class of the group at `groupIndex`, cycling through `groupTones`. */
export function groupToneClass(groupIndex: number): string {
  return groupToneClasses[groupTones[groupIndex % groupTones.length]]
}

/** The rc glossary term a component card stands for, found by its program name or name. */
export function itemTerm(item: ComponentItem): GlossaryTerm | undefined {
  const term = findTerm(item.code ?? item.name)
  return term?.kind === 'rc' ? term : undefined
}

/**
 * The tone class of a card: its glossary term's tone (`glossary/tones.css`), so the card, the
 * term in prose, and the diagram node share one colour; otherwise its group's tone.
 */
export function itemToneClass(item: ComponentItem, groupIndex: number): string {
  const term = itemTerm(item)
  return term ? toneVarsClass(termTone(term)) : groupToneClass(groupIndex)
}

/**
 * The anchor of a card: its glossary term's id, so a term links to
 * `guide/get-started/components/README.md#<id>` and lands on its card.
 */
export function itemAnchor(item: ComponentItem): string | undefined {
  return itemTerm(item)?.id
}
