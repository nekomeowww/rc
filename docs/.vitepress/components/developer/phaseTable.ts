/*
 * The reconcilex quick-start table (pkg/k8s/reconcilex/README.md) that `<PhaseTableDemo>`
 * simulates: ImageResolved and PodReady count toward Ready, PodReady needs ImageResolved, and
 * Outdated has the FalseIsHealthy polarity. The rules follow the README: an unhealthy need
 * blocks Act, a healthy observation stays healthy while blocked, an unhealthy one becomes
 * reason Blocked, and Ready copies the first counted condition that is not healthy, in
 * ConditionSet.Types order.
 */

/** The phases of the table, in ConditionSet.Types order. */
export type PhaseName = 'ImageResolved' | 'PodReady' | 'Outdated'

/** Whether each phase's Observe step returns a healthy result. */
export type Observations = Record<PhaseName, boolean>

/** A condition as a phase writes it. `ok` tells whether it is healthy for its polarity. */
export interface PhaseCondition {
  status: 'True' | 'False'
  reason: string
  message?: string
  ok: boolean
}

/** One row of the table: a phase, what it needs, whether its Act runs, and its condition. */
export interface PhaseRow {
  name: PhaseName
  needs?: PhaseName
  counts: boolean
  falseIsHealthy?: boolean
  hasAct: boolean
  act?: 'runs' | 'blocked'
  cond: PhaseCondition
}

/** Plans the rows the phases produce for the given observations. */
export function planPhaseRows(healthy: Observations): PhaseRow[] {
  const image: PhaseCondition = healthy.ImageResolved
    ? { status: 'True', reason: 'Resolved', ok: true }
    : { status: 'False', reason: 'ImageNotFound', message: 'image tag not found', ok: false }

  const needOk = image.ok
  let pod: PhaseCondition
  if (healthy.PodReady)
    pod = { status: 'True', reason: 'PodRunning', ok: true }
  else if (!needOk)
    pod = { status: 'False', reason: 'Blocked', message: `Waiting for ImageResolved: ${image.message}`, ok: false }
  else
    pod = { status: 'False', reason: 'PodPending', message: 'Pod is pending', ok: false }

  const outdated: PhaseCondition = healthy.Outdated
    ? { status: 'False', reason: 'UpToDate', ok: true }
    : { status: 'True', reason: 'SpecChanged', ok: false }

  return [
    { name: 'ImageResolved', counts: true, hasAct: false, cond: image },
    { name: 'PodReady', needs: 'ImageResolved', counts: true, hasAct: true, act: needOk ? 'runs' : 'blocked', cond: pod },
    { name: 'Outdated', counts: false, falseIsHealthy: true, hasAct: false, cond: outdated },
  ]
}

/** Derives Ready: a copy of the first counted condition that is not healthy, or True. */
export function deriveReady(rows: PhaseRow[]): PhaseCondition {
  const first = rows.find(row => row.counts && !row.cond.ok)
  if (!first)
    return { status: 'True', reason: 'Ready', ok: true }

  return { status: 'False', reason: first.cond.reason, message: first.cond.message, ok: false }
}
