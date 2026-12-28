import type { Entity, Plot } from './layout'
import type { Vec3 } from './motion'

import { describe, expect, it } from 'vitest'

import {
  buildPlot,
  cameraFrames,
  centralLanes,
  chapterAt,
  chapters,
  fieldId,
  fieldReach,
  isPlaced,
  kindsOf,
  layouts,
  mirrorPlot,
  moveEntity,
  planCentral,
  planClusters,
  planField,
  planFloor,
  planPlot,
  plotSize,
  seeded,
  sumStats,
} from './layout'
import { bezierPoint } from './motion'

const blocks = new Set(['repository', 'worktree', 'workspace', 'environment', 'device', 'gateway', 'dock'])

/** Whether a point is on or inside an entity's footprint, and at a height the entity spans. */
function touches(e: Entity, p: Vec3, margin = 0.02): boolean {
  const dx = p.x - e.at.x
  const dz = p.z - e.at.z
  const flat = e.footprint.round
    ? Math.hypot(dx, dz) <= e.footprint.w / 2 + margin
    : Math.abs(dx) <= e.footprint.w / 2 + margin && Math.abs(dz) <= e.footprint.d / 2 + margin
  return flat && p.y >= e.at.y - 0.05 && p.y <= e.at.y + e.top + 0.3
}

function curveOf(e: Entity) {
  return e.parts[0].curve!
}

function nearCurve(p: Vec3, links: Entity[], self: Entity): boolean {
  return links.some((l) => {
    if (l === self)
      return false
    for (let k = 0; k <= 64; k++) {
      const q = bezierPoint(curveOf(l), k / 64)
      if (Math.hypot(q.x - p.x, q.y - p.y, q.z - p.z) < 0.08)
        return true
    }
    return false
  })
}

/** Connections whose ends do not meet what they say they join. */
function looseEnds(entities: Entity[], byId: (id: string) => Entity | undefined, external = (p: Vec3) => p.x > plotSize.x): string[] {
  const links = entities.filter(e => e.kind === 'link')
  const loose: string[] = []
  for (const link of links) {
    const curve = curveOf(link)
    const ends = [curve[0], curve[3]]
    link.joins!.forEach((id, n) => {
      const p = ends[n]
      if (id === null) {
        if (!external(p) && !nearCurve(p, links, link))
          loose.push(`${link.id}[${n}] meets nothing`)
        return
      }
      const target = byId(id)
      if (!target)
        loose.push(`${link.id}[${n}] joins missing ${id}`)
      else if (!touches(target, p))
        loose.push(`${link.id}[${n}] misses ${id}`)
    })
  }
  return loose
}

function overlaps(plot: Plot): string[] {
  const solid = plot.entities.filter(e => blocks.has(e.kind) && !e.id.startsWith('cluster-'))
  const found: string[] = []
  const half = (e: Entity) => ({ w: e.footprint.w / 2, d: (e.footprint.round ? e.footprint.w : e.footprint.d) / 2 })
  for (let a = 0; a < solid.length; a++) {
    const A = solid[a]
    const ha = half(A)
    if (A.at.x - ha.w < -0.01 || A.at.x + ha.w > plotSize.x + 0.01 || A.at.z - ha.d < -0.01 || A.at.z + ha.d > plotSize.z + 0.01)
      found.push(`${A.id} leaves the plot`)
    for (let b = a + 1; b < solid.length; b++) {
      const B = solid[b]
      const hb = half(B)
      if (Math.abs(A.at.x - B.at.x) < ha.w + hb.w - 0.05 && Math.abs(A.at.z - B.at.z) < ha.d + hb.d - 0.05)
        found.push(`${A.id} overlaps ${B.id}`)
    }
  }
  return found
}

describe('planCentral', () => {
  const entities = planCentral()
  const byId = new Map(entities.map(e => [e.id, e]))

  it('gives every block a unique id', () => {
    expect(byId.size).toBe(entities.length)
  })

  it('builds one Worktree, Workspace, and roof of layers per lane', () => {
    for (const kind of ['worktree', 'workspace', 'layers'] as const)
      expect(entities.filter(e => e.kind === kind)).toHaveLength(centralLanes.length)
  })

  it('puts an agent on every lane that has one, off the roof of its Workspace', () => {
    const agentsOnFloor = entities.filter(e => e.kind === 'agent')
    expect(agentsOnFloor).toHaveLength(centralLanes.filter(l => l.agent).length)
    for (const agent of agentsOnFloor) {
      const ws = byId.get(`workspace-${agent.lane}`)!
      expect(touches(ws, agent.at, -0.05)).toBe(false)
    }
  })

  it('ends every connection on the blocks it joins', () => {
    expect(looseEnds(entities, id => byId.get(id))).toEqual([])
  })

  it('builds each block after the connection that leads to it', () => {
    for (const e of entities.filter(e => e.after)) {
      const lead = byId.get(e.after!)!
      // Only a rail drop follows a block: it rises from the Workspace it feeds.
      expect(lead.kind === 'link' || (e.kind === 'link' && e.joins?.[1] === `layers-${lead.lane}`)).toBe(true)
      expect(lead.chapter).toBe(e.chapter)
      expect(lead.order).toBeLessThan(e.order)
    }
  })

  it('builds every block in a chapter of the story', () => {
    for (const e of entities)
      expect(chapters).toContain(e.chapter)
  })
})

describe('seeded', () => {
  it('repeats the same sequence for the same position', () => {
    const a = seeded(2, -1)
    const b = seeded(2, -1)
    expect([a(), a(), a()]).toEqual([b(), b(), b()])
  })

  it('differs between positions', () => {
    expect(seeded(1, 0)()).not.toBe(seeded(0, 1)())
  })
})

describe('buildPlot', () => {
  describe.each(layouts.flatMap(layout => [1, 2, 3].map(seed => ({ layout, seed }))))('$layout (seed $seed)', ({ layout, seed }) => {
    const plot = buildPlot(layout, seeded(seed, layouts.indexOf(layout)))
    const byId = new Map(plot.entities.map(e => [e.id, e]))

    it('ends every connection on a block', () => {
      expect(looseEnds(plot.entities, id => byId.get(id))).toEqual([])
    })

    it('keeps its blocks apart and on the plot', () => {
      expect(overlaps(plot)).toEqual([])
    })

    it('connects every Workspace', () => {
      const joined = new Set(plot.entities.flatMap(e => e.joins ?? []))
      const pool = plot.entities.some(e => e.kind === 'pool')
      for (const ws of plot.entities.filter(e => e.kind === 'workspace')) {
        // Ready Workspaces of a warm pool wait on its tray until an agent claims one.
        if (!(pool && ws.parts[1].paint === 'idle'))
          expect(joined.has(ws.id), ws.id).toBe(true)
      }
    })
  })

  it('counts what it builds', () => {
    for (const layout of layouts) {
      const plot = buildPlot(layout, seeded(9, 9))
      expect(plot.entities.filter(e => e.kind === 'repository')).toHaveLength(plot.stats.repositories)
      expect(plot.entities.filter(e => e.kind === 'worktree')).toHaveLength(plot.stats.worktrees)
      expect(plot.entities.filter(e => e.kind === 'workspace')).toHaveLength(plot.stats.workspaces)
      expect(plot.crowd).toHaveLength(plot.stats.agents)
    }
  })
})

describe('planPlot', () => {
  it('lays out a plot the same way every time', () => {
    expect(planPlot(3, -2)).toEqual(planPlot(3, -2))
  })
})

describe('mirrorPlot', () => {
  it('keeps every block connected and turns the dock to the left edge', () => {
    const plot = mirrorPlot(buildPlot('pipeline', seeded(4, 4)))
    const byId = new Map(plot.entities.map(e => [e.id, e]))
    expect(looseEnds(plot.entities, id => byId.get(id), p => p.x < 0)).toEqual([])
    expect(plot.entities.find(e => e.kind === 'dock')!.at.x).toBeLessThan(plotSize.x / 2)
  })
})

describe('planClusters', () => {
  const clusters = planClusters()

  it('covers every plot exactly once', () => {
    const cells = clusters.flatMap(c => Array.from({ length: c.w * c.h }, (_, n) => `${c.i + (n % c.w)},${c.j + Math.floor(n / c.w)}`))
    expect(new Set(cells).size).toBe(cells.length)
    expect(cells).toHaveLength((fieldReach.i * 2 + 1) * (fieldReach.j * 2 + 1))
  })

  it('joins some plots into clusters', () => {
    expect(clusters.some(c => c.w * c.h > 1)).toBe(true)
    expect(clusters.some(c => c.w * c.h === 1)).toBe(true)
  })
})

describe('planFloor', () => {
  it('lays one floor plate per cluster', () => {
    const clusters = planClusters()
    expect(planFloor(clusters)).toHaveLength(clusters.length)
  })
})

describe('planField', () => {
  const field = planField()

  it('fills every plot but the central one', () => {
    expect(field).toHaveLength((fieldReach.i * 2 + 1) * (fieldReach.j * 2 + 1) - 1)
    expect(field.some(p => p.i === 0 && p.j === 0)).toBe(false)
  })

  it('orders plots from near to far', () => {
    expect(field.map(p => p.order)).toEqual(field.map((_, k) => k))
  })

  it('uses most layouts somewhere on the field', () => {
    expect(new Set(field.map(p => p.plot.layout)).size).toBeGreaterThanOrEqual(12)
  })

  it('ends every dock line and bridge on a gateway or dock', () => {
    const world = new Map<string, Entity>(planCentral().map(e => [e.id, e]))
    const shifted: Entity[] = []
    for (const q of field) {
      for (const e of q.plot.entities) {
        const moved = moveEntity(e, v => ({ ...v, x: v.x + q.origin.x, z: v.z + q.origin.z }))
        world.set(fieldId(q, e.id), moved)
        if (e.id.startsWith('dockline') || e.id.startsWith('bridge'))
          shifted.push(moved)
      }
    }
    expect(shifted.length).toBeGreaterThan(10)
    expect(looseEnds(shifted, id => world.get(id))).toEqual([])
  })
})

describe('cameraFrames', () => {
  it('has a camera frame for every chapter', () => {
    for (const c of chapters)
      expect(cameraFrames[c]).toBeDefined()
  })
})

describe('chapterAt', () => {
  it('maps scroll progress to a chapter', () => {
    expect(chapterAt(0)).toBe('hero')
    expect(chapterAt(1)).toBe('field')
    expect(chapterAt(-1)).toBe('hero')
  })
})

describe('isPlaced', () => {
  it('shows the whole setup in the hero and builds it again chapter by chapter', () => {
    expect(isPlaced({ chapter: 'gateway' }, 'hero')).toBe(true)
    expect(isPlaced({ chapter: 'gateway' }, 'repository')).toBe(false)
    expect(isPlaced({ chapter: 'repository' }, 'worktree')).toBe(true)
  })

  it('takes a block away after its last chapter', () => {
    expect(isPlaced({ chapter: 'gateway', until: 'gateway' }, 'gateway')).toBe(true)
    expect(isPlaced({ chapter: 'gateway', until: 'gateway' }, 'field')).toBe(false)
  })
})

describe('kindsOf', () => {
  it('names the kinds each chapter adds', () => {
    expect(kindsOf('features')).toEqual(['feature'])
    expect(kindsOf('repository')).toEqual(['repository'])
  })
})

describe('sumStats', () => {
  it('adds up the counts of several plots', () => {
    const one = { repositories: 1, worktrees: 2, workspaces: 3, agents: 4 }
    expect(sumStats([one, one])).toEqual({ repositories: 2, worktrees: 4, workspaces: 6, agents: 8 })
    expect(sumStats([])).toEqual({ repositories: 0, worktrees: 0, workspaces: 0, agents: 0 })
  })
})
