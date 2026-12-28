import { describe, expect, it } from 'vitest'

import { deriveReady, planPhaseRows } from './phaseTable'

const allHealthy = { ImageResolved: true, PodReady: true, Outdated: true }

describe('planPhaseRows', () => {
  it('runs every Act when all observations are healthy', () => {
    const rows = planPhaseRows(allHealthy)

    expect(rows.map(row => row.cond.ok)).toEqual([true, true, true])
    expect(rows[1].act).toBe('runs')
  })

  it('blocks PodReady when ImageResolved is unhealthy', () => {
    const rows = planPhaseRows({ ...allHealthy, ImageResolved: false })

    expect(rows[1].act).toBe('blocked')
    expect(rows[1].cond).toEqual({ status: 'True', reason: 'PodRunning', ok: true })
  })

  it('reports reason Blocked for an unhealthy observation whose need is unhealthy', () => {
    const rows = planPhaseRows({ ...allHealthy, ImageResolved: false, PodReady: false })

    expect(rows[1].cond.reason).toBe('Blocked')
    expect(rows[1].cond.message).toBe('Waiting for ImageResolved: image tag not found')
  })

  it('writes Outdated=True when it is unhealthy, as FalseIsHealthy', () => {
    expect(planPhaseRows({ ...allHealthy, Outdated: false })[2].cond).toEqual({ status: 'True', reason: 'SpecChanged', ok: false })
  })
})

describe('deriveReady', () => {
  it('is True when every counted condition is healthy', () => {
    expect(deriveReady(planPhaseRows({ ...allHealthy, Outdated: false })).status).toBe('True')
  })

  it('copies the first counted condition that is not healthy', () => {
    const ready = deriveReady(planPhaseRows({ ImageResolved: false, PodReady: false, Outdated: true }))

    expect(ready).toEqual({ status: 'False', reason: 'ImageNotFound', message: 'image tag not found', ok: false })
  })
})
