import type { ComponentItem } from './types'

import { describe, expect, it } from 'vitest'

import { componentTitle, groupToneClass, itemAnchor, itemToneClass, splitCode } from './types'

const item: ComponentItem = {
  icon: 'i-lucide-box',
  name: 'Example tool',
  code: 'example-tool',
  role: 'Does `one` thing.',
  kind: 'binary',
  path: 'cmd/example-tool',
  does: 'It works.',
  talks: 'Nothing.',
  links: [],
}

describe('componentTitle', () => {
  it('joins the name and the program name', () => {
    expect(componentTitle(item)).toBe('Example tool example-tool')
  })

  it('is the name alone without a program name', () => {
    expect(componentTitle({ ...item, code: undefined })).toBe('Example tool')
  })
})

describe('splitCode', () => {
  it('marks the segments between backticks as code', () => {
    expect(splitCode('Does `one` thing.')).toEqual([
      { part: 'Does ', code: false },
      { part: 'one', code: true },
      { part: ' thing.', code: false },
    ])
  })
})

describe('groupToneClass', () => {
  it('cycles through the group tones', () => {
    expect(groupToneClass(4)).toBe(groupToneClass(0))
    expect(groupToneClass(1)).not.toBe(groupToneClass(0))
  })
})

describe('itemToneClass', () => {
  it('uses the group tone for a component that is no glossary term', () => {
    expect(itemAnchor(item)).toBeUndefined()
    expect(itemToneClass(item, 2)).toBe(groupToneClass(2))
  })
})
