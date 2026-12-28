import { describe, expect, it } from 'vitest'

import {
  bezierPoint,
  buildSeconds,
  commitsAt,
  dwellSeconds,
  easeOutBack,
  ghostLead,
  glidePose,
  lastCommitAt,
  maxBuildSpread,
  partSeconds,
  partStart,
  smootherstep,
  straight,
  swarmPose,
  travelSeconds,
} from './motion'

const origin = { x: 0, y: 0, z: 0 }

describe('smootherstep', () => {
  it('runs from 0 to 1 and clamps', () => {
    expect(smootherstep(-1)).toBe(0)
    expect(smootherstep(0.5)).toBeCloseTo(0.5)
    expect(smootherstep(2)).toBe(1)
  })
})

describe('easeOutBack', () => {
  it('starts at 0 and settles at 1', () => {
    expect(easeOutBack(0)).toBeCloseTo(0)
    expect(easeOutBack(1)).toBe(1)
    expect(easeOutBack(2)).toBe(1)
  })

  it('overshoots on the way', () => {
    const peak = Math.max(...Array.from({ length: 50 }, (_, k) => easeOutBack(k / 50)))
    expect(peak).toBeGreaterThan(1)
  })
})

describe('partStart', () => {
  it('lets the ghost show before the first part grows', () => {
    expect(partStart(0, 5)).toBe(ghostLead)
    expect(partStart(0, 1)).toBe(ghostLead)
  })

  it('starts parts in order and caps the spread', () => {
    expect(partStart(1, 5)).toBeGreaterThan(partStart(0, 5))
    expect(partStart(39, 40) - partStart(0, 40)).toBeLessThanOrEqual(maxBuildSpread + 1e-9)
  })
})

describe('buildSeconds', () => {
  it('ends when the last part has grown', () => {
    expect(buildSeconds(4)).toBeCloseTo(partStart(3, 4) + partSeconds)
  })
})

describe('glidePose', () => {
  const a = { x: 0, y: 2, z: 0 }
  const b = { x: 4, y: 2, z: 0 }
  const leg = dwellSeconds + travelSeconds

  it('works at one station with a full beam', () => {
    const p = glidePose(3, [a])
    expect(p.beam).toBe(1)
    expect(p.station).toBe(0)
    expect(Math.hypot(p.x - a.x, p.z - a.z)).toBeLessThan(0.15)
  })

  it('dwells at each station with its beam on, and glides between them with it off', () => {
    const working = glidePose(dwellSeconds / 2, [a, b])
    expect(working.station).toBe(0)
    expect(working.beam).toBeCloseTo(1)
    const gliding = glidePose(dwellSeconds + travelSeconds / 2, [a, b])
    expect(gliding.beam).toBe(0)
    expect(gliding.travel).toBeCloseTo(0.5)
    expect(gliding.heading.x).toBeCloseTo(1)
    expect(gliding.y).toBeGreaterThan(a.y + 0.3)
    expect(glidePose(leg + dwellSeconds / 2, [a, b]).station).toBe(1)
  })

  it('moves without jumps', () => {
    let prev = glidePose(0, [a, b])
    for (let t = 0.01; t < leg * 2; t += 0.01) {
      const p = glidePose(t, [a, b])
      expect(Math.hypot(p.x - prev.x, p.y - prev.y, p.z - prev.z)).toBeLessThan(0.05)
      prev = p
    }
  })

  it('fades its beam in and out instead of switching it', () => {
    expect(glidePose(0.05, [a, b]).beam).toBeLessThan(0.1)
    expect(glidePose(dwellSeconds - 0.05, [a, b]).beam).toBeLessThan(0.1)
  })
})

describe('lastCommitAt', () => {
  const cycle = dwellSeconds + travelSeconds

  it('has no commit before the first one is made', () => {
    expect(lastCommitAt(1, 1)).toBeNull()
  })

  it('makes the first commit while the agent works at its first station', () => {
    const first = lastCommitAt(dwellSeconds, 1)!
    expect(first).toBeGreaterThan(0)
    expect(first).toBeLessThan(dwellSeconds)
    expect(lastCommitAt(first + cycle + 0.5, 1)).toBeCloseTo(first + cycle)
  })

  it('commits once per round of stations', () => {
    const first = lastCommitAt(dwellSeconds, 2)!
    expect(lastCommitAt(first + cycle * 2 - 0.01, 2)).toBeCloseTo(first)
  })
})

describe('commitsAt', () => {
  it('has no commit before the first one is made', () => {
    expect(commitsAt(1, 1)).toBe(0)
  })

  it('adds one commit per cycle and empties a full stack', () => {
    const first = lastCommitAt(dwellSeconds, 1)!
    const cycle = dwellSeconds + travelSeconds
    expect(commitsAt(first + 0.01, 1)).toBe(1)
    expect(commitsAt(first + cycle + 0.01, 1)).toBe(2)
    expect(commitsAt(first + cycle * 3 + 0.01, 1)).toBe(0)
  })
})

describe('swarmPose', () => {
  it('keeps every agent near its Workspace and above the roof', () => {
    for (let k = 0; k < 12; k++) {
      const p = swarmPose(k * 0.7, origin, k, 12, 2)
      expect(Math.hypot(p.x, p.z)).toBeLessThanOrEqual(2.5 + 1e-9)
      expect(p.y).toBeGreaterThan(0)
      expect(p.beam).toBeGreaterThanOrEqual(0)
      expect(p.beam).toBeLessThanOrEqual(1)
    }
  })
})

describe('straight', () => {
  const a = { x: 0, y: 0, z: 0 }
  const b = { x: 4, y: 0, z: 2 }

  it('draws a straight line through its midpoint', () => {
    const mid = bezierPoint(straight(a, b), 0.5)
    expect(mid.x).toBeCloseTo(2)
    expect(mid.z).toBeCloseTo(1)
  })
})

describe('bezierPoint', () => {
  const a = { x: 0, y: 0, z: 0 }
  const b = { x: 4, y: 0, z: 2 }

  it('runs from start to end', () => {
    const curve = straight(a, b)
    expect(bezierPoint(curve, 0)).toEqual(a)
    expect(bezierPoint(curve, 1)).toEqual(b)
  })

  it('clamps to the ends of the curve', () => {
    const curve = straight(a, b)
    expect(bezierPoint(curve, -1)).toEqual(a)
    expect(bezierPoint(curve, 2)).toEqual(b)
  })
})
