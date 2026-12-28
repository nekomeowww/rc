import { describe, expect, it } from 'vitest'

import { messages } from '.'

function keyPaths(value: unknown, prefix = ''): string[] {
  if (value == null || typeof value !== 'object')
    return [prefix]

  return Object.entries(value).flatMap(([key, child]) => keyPaths(child, prefix ? `${prefix}.${key}` : key))
}

describe('messages', () => {
  it('has the same keys in every locale', () => {
    const [first, ...rest] = Object.keys(messages)
    const expected = keyPaths(messages[first]).sort()
    for (const locale of rest)
      expect(keyPaths(messages[locale]).sort(), locale).toEqual(expected)
  })
})
