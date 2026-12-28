import type { TreeNode } from './types'

import { describe, expect, it } from 'vitest'

import { collectDirKeys, toTreeEntries } from './fileTree'

const nodes: TreeNode[] = [
  { name: 'cmd/', open: true, children: [{ name: 'main.go' }, { name: 'docs/', children: [{ name: 'README.md' }] }] },
  { name: 'docs/', children: [{ name: 'README.md' }] },
  { name: 'empty/', open: true, children: [] },
  { name: 'Makefile' },
]

describe('toTreeEntries', () => {
  it('keys each node by its path', () => {
    const entries = toTreeEntries(nodes)

    expect(entries.map(entry => entry.key)).toEqual(['/cmd/', '/docs/', '/empty/', '/Makefile'])
    expect(entries[0].children?.[1].children?.[0].key).toBe('/cmd//docs//README.md')
  })

  it('treats a node without children as a file', () => {
    const entries = toTreeEntries(nodes)

    expect(entries[2].children).toBeUndefined()
    expect(entries[3].children).toBeUndefined()
  })
})

describe('collectDirKeys', () => {
  it('collects every directory', () => {
    expect(collectDirKeys(toTreeEntries(nodes))).toEqual(['/cmd/', '/cmd//docs/', '/docs/'])
  })

  it('collects only the directories that match', () => {
    expect(collectDirKeys(toTreeEntries(nodes), entry => !!entry.node.open)).toEqual(['/cmd/'])
  })
})
