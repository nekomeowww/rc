import type { InjectionKey, VNodeChild } from 'vue'

import { inject, provide } from 'vue'

/** The details that one diagram node shows. */
export interface MermaidNodeDetail {
  /** Names the node for assistive technology and heads the popover. */
  title: string
  /** Short text of the hover and focus tooltip. */
  tooltip: string
  /** Heading row of the popover. Defaults to `title`. */
  header?: () => VNodeChild
  /** The popover body. */
  body: () => VNodeChild
}

/** Details of the nodes of one diagram, by node id (the id in the Mermaid source). */
export type MermaidNodeDetails = Record<string, MermaidNodeDetail>

/** Words the diagram shows around node details. */
export interface MermaidDetailsLabels {
  close: string
}

export interface MermaidDetailsSet {
  nodes: MermaidNodeDetails
  labels: MermaidDetailsLabels
  /** CSS width of the desktop popover. */
  width?: string
}

const key: InjectionKey<Record<string, MermaidDetailsSet>> = Symbol('rc-mermaid-details')

/**
 * Attaches node details to the diagrams of the calling page. Call it in the page's
 * `<script setup>`; a fence written as ```` ```mermaid details=<name> ```` reads `sets[name]`.
 */
export function provideMermaidDetails(sets: Record<string, MermaidDetailsSet>) {
  provide(key, sets)
}

/** Reads the node details that the page attached under `name`, if any. */
export function injectMermaidDetails(name: string | undefined): MermaidDetailsSet | undefined {
  if (!name)
    return undefined
  return inject(key, {})[name]
}
