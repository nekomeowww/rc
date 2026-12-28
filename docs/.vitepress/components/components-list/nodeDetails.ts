import type { MermaidDetailsSet } from '../shared/mermaidDetails'
import type { ComponentGridLabels, ComponentGroup } from './types'

import { h } from 'vue'

import ComponentDetails from './ComponentDetails.vue'
import ComponentTitle from './ComponentTitle.vue'
import { componentTitle, itemToneClass } from './types'

/**
 * Builds Mermaid node details from the Components page data, so a diagram node opens
 * the same details as its card. `nodes` maps a node id in the diagram to the full title of
 * a component (`componentTitle`, for example `Pod supervisor rc-kube`).
 */
export function componentNodeDetails(options: {
  groups: ComponentGroup[]
  labels: ComponentGridLabels
  sourceBase: string
  nodes: Record<string, string>
}): MermaidDetailsSet {
  const byTitle = new Map(options.groups.flatMap((group, index) =>
    group.items.map(item => [componentTitle(item), { item, toneClass: itemToneClass(item, index) }] as const),
  ))

  const nodes: MermaidDetailsSet['nodes'] = {}
  for (const [id, title] of Object.entries(options.nodes)) {
    const found = byTitle.get(title)
    if (!found)
      throw new Error(`componentNodeDetails: no component titled "${title}" for node "${id}"`)
    const { item, toneClass } = found
    nodes[id] = {
      title,
      tooltip: item.role.replaceAll('`', ''),
      header: () => h(ComponentTitle, { item, toneClass, withIcon: true }),
      body: () => h(ComponentDetails, { item, labels: options.labels, sourceBase: options.sourceBase }),
    }
  }

  return { nodes, labels: { close: options.labels.close }, width: '24rem' }
}
