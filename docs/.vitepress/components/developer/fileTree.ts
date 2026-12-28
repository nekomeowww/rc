import type { TreeNode } from './types'

/** A `TreeNode` with the path key that tells it apart from nodes of the same name. */
export interface TreeEntry {
  /** The path from the root, such as `/cmd//rc-kube/`. Unique in one tree. */
  key: string
  node: TreeNode
  /** Child entries; set only when the node has at least one child, so it is a directory. */
  children?: TreeEntry[]
}

/** Wraps `nodes` in entries keyed by their path, for `TreeRoot`'s `getKey` and `getChildren`. */
export function toTreeEntries(nodes: TreeNode[], parent = ''): TreeEntry[] {
  return nodes.map((node) => {
    const key = `${parent}/${node.name}`
    const children = node.children?.length ? toTreeEntries(node.children, key) : undefined

    return { key, node, children }
  })
}

/** The keys of every directory entry under `entries`, or only of those that `match`. */
export function collectDirKeys(entries: TreeEntry[], match: (entry: TreeEntry) => boolean = () => true): string[] {
  return entries.flatMap(entry => entry.children
    ? [...(match(entry) ? [entry.key] : []), ...collectDirKeys(entry.children, match)]
    : [])
}
