import type { GlossaryTerm } from '.'
import type { MermaidDetailsSet, MermaidNodeDetails } from '../shared/mermaidDetails'

import { h } from 'vue'

import { messages } from '../../locales'
import { findTerm } from '.'
import { pageLocale } from './links'
import TermDetails from './TermDetails.vue'
import TermName from './TermName.vue'

/*
 * Automatic node details for Mermaid diagrams: a node whose label or id names a glossary
 * term gets that term's summary as its tooltip, and its concept, guide, and reference links
 * in its popover. Explicit details (```` ```mermaid details=<name> ````) win over these.
 */

/** A rendered flowchart node: its id in the Mermaid source and its label lines. */
export interface MermaidNodeLabel {
  id: string
  lines: string[]
}

/**
 * Reads the nodes of a rendered flowchart and the lines of each label: the parts of an HTML
 * label between `<br>`s, or the rows (`<tspan>` children of `<text>`) of an SVG label.
 */
export function readMermaidNodes(root: SVGSVGElement): MermaidNodeLabel[] {
  return Array.from(root.querySelectorAll<SVGGElement>('g.node[data-id]')).map((node) => {
    const id = node.dataset.id ?? ''
    const html = node.querySelector('.nodeLabel')
    if (html)
      return { id, lines: htmlLines(html) }
    const text = node.querySelector('text')
    const rows = text ? Array.from(text.children).filter(row => row.tagName.toLowerCase() === 'tspan') : []
    const lines = (rows.length ? rows : text ? [text] : []).map(row => row.textContent?.trim() ?? '')
    return { id, lines: lines.filter(Boolean) }
  })
}

function htmlLines(el: Element): string[] {
  const lines = ['']
  const walk = (node: Node) => {
    if (node.nodeType === Node.ELEMENT_NODE && (node as Element).tagName.toLowerCase() === 'br') {
      lines.push('')
      return
    }
    if (node.nodeType === Node.TEXT_NODE) {
      lines[lines.length - 1] += node.textContent ?? ''
      return
    }
    for (const child of Array.from(node.childNodes))
      walk(child)
  }
  walk(el)
  return lines.map(line => line.trim()).filter(Boolean)
}

/**
 * Finds the glossary term a node names: its whole first label line, the line without a
 * trailing parenthesis (`Worktree (child PVC)`), the first two lines joined when the first
 * ends in a hyphen (`rc-data-plane-` and `gateway`), then its id. Only whole names match, so
 * `Workspace Pod` never matches `Workspace`.
 */
export function matchNodeTerm(node: MermaidNodeLabel): GlossaryTerm | undefined {
  const [first = '', second = ''] = node.lines
  const candidates = [
    first,
    first.replace(/\s*[(（].*[)）]\s*$/, ''),
    first.endsWith('-') ? first + second : '',
    node.id,
  ]
  for (const candidate of candidates) {
    const term = candidate ? findTerm(candidate) : undefined
    if (term)
      return term
  }
  return undefined
}

/** Builds details for every node of a diagram that names a glossary term. */
export function glossaryNodeDetails(nodes: MermaidNodeLabel[], relativePath: string): MermaidDetailsSet {
  const locale = pageLocale(relativePath)
  const details: MermaidNodeDetails = {}
  for (const node of nodes) {
    const term = matchNodeTerm(node)
    if (!term)
      continue
    const name = term.name[locale]
    details[node.id] = {
      title: name,
      tooltip: term.summary[locale],
      header: () => h(TermName, { term, name }),
      body: () => h(TermDetails, { term, relativePath }),
    }
  }
  // NOTICE: this runs outside component setup, so it reads the locale messages directly
  // instead of through `useI18n`.
  const { close } = messages[locale].rc.shared as { close: string }
  return { nodes: details, labels: { close }, width: '20rem' }
}

/**
 * Combines a page's explicit details with the automatic ones. An explicit node wins, and the
 * explicit set's labels and width apply to the whole diagram when there is one.
 */
export function mergeMermaidDetails(explicit: MermaidDetailsSet | undefined, auto: MermaidDetailsSet | undefined): MermaidDetailsSet | undefined {
  if (!explicit)
    return auto && Object.keys(auto.nodes).length ? auto : undefined
  if (!auto)
    return explicit
  return {
    ...explicit,
    nodes: { ...auto.nodes, ...explicit.nodes },
  }
}
