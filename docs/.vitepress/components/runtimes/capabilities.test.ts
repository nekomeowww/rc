import { describe, expect, it } from 'vitest'

import { capabilityCells, capabilityMark, runtimeOrder } from './capabilities'

describe('capabilityCells', () => {
  it('has a cell for every runtime column in every row', () => {
    for (const cells of Object.values(capabilityCells))
      expect(Object.keys(cells).sort()).toEqual([...runtimeOrder].sort())
  })
})

describe('capabilityMark', () => {
  it('returns the verdict of a cell', () => {
    expect(capabilityMark('untrusted', 'runc')).toBe('no')
    expect(capabilityMark('docker', 'runc')).toBe('partial')
    expect(capabilityMark('noKvm', 'kata')).toBe('no')
    expect(capabilityMark('untrusted', 'sysbox')).toBe('unknown')
  })

  it('returns undefined for a row that holds a value', () => {
    expect(capabilityMark('warmResume', 'gvisor')).toBeUndefined()
    expect(capabilityMark('maturity', 'runc')).toBeUndefined()
  })
})
