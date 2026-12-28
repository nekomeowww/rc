import { describe, expect, it } from 'vitest'

import { conveyorPaths, decals, delay, gridLines, polygon, project, shapes, tags, viewBox } from './hero-figure'

describe('project', () => {
  it('puts the origin at the origin', () => {
    expect(project(0, 0, 0)).toEqual({ x: 0, y: 0 })
  })

  it('maps x right and down, y left and down, z up in a 2:1 projection', () => {
    expect(project(1, 0, 0)).toEqual({ x: 44, y: 22 })
    expect(project(0, 1, 0)).toEqual({ x: -44, y: 22 })
    expect(project(0, 0, 1)).toEqual({ x: 0, y: -42 })
  })
})

describe('polygon', () => {
  it('formats points to one decimal', () => {
    expect(polygon([{ x: 1, y: 2.25 }, { x: -3.14, y: 0 }])).toBe('1.0,2.3 -3.1,0.0')
  })
})

describe('hero figure', () => {
  it('draws every block with three faces, and seams only on the Environment', () => {
    expect(shapes.map(s => s.id)).toEqual(['plate', 'repository', 'worktreeA', 'worktreeB', 'environment', 'workspace', 'agent'])
    expect(shapes.filter(s => s.seams.length).map(s => s.id)).toEqual(['environment'])
  })

  it('keeps the drawing size', () => {
    expect(viewBox.x).toBeCloseTo(-174.4)
    expect(viewBox.y).toBeCloseTo(-52)
    expect(viewBox.w).toBeCloseTo(401.6)
    expect(viewBox.h).toBeCloseTo(277.2)
  })

  it('lays out the plate grid, conveyors, decals, and tags', () => {
    expect(gridLines).toHaveLength(15)
    expect(conveyorPaths).toHaveLength(4)
    expect(decals.map(d => d.id)).toEqual(['repository', 'worktreeA', 'worktreeB', 'workspace', 'agent'])
    expect(tags.map(t => [t.id, t.side])).toEqual([
      ['repository', 'left'],
      ['worktreeA', 'up'],
      ['environment', 'down'],
      ['workspace', 'right'],
      ['agent', 'right'],
    ])
  })

  it('staggers the blocks by 90ms', () => {
    expect(delay('plate')).toBe('0ms')
    expect(delay('agent')).toBe('540ms')
  })
})
