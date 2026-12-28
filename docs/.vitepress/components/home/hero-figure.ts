// @unocss-include: the block icons are class names, so UnoCSS must scan this file.
/*
 * The hero illustration of the landing page: rc's resources as blocks on a cluster plate,
 * drawn in a 2:1 isometric projection. A grid point (x, y, z) lands at screen
 * ((x - y) * A, (x + y) * A / 2 - z * H).
 */
const A = 44
const H = 42

export interface Point { x: number, y: number }

export function project(x: number, y: number, z: number): Point {
  return { x: (x - y) * A, y: ((x + y) * A) / 2 - z * H }
}

export type HeroTone = 'plate' | 'block' | 'env' | 'accent'

export type HeroBlockId = 'plate' | 'repository' | 'worktreeA' | 'worktreeB' | 'environment' | 'workspace' | 'agent'

interface Box {
  id: HeroBlockId
  x: number
  y: number
  z: number
  w: number
  d: number
  h: number
  tone: HeroTone
  icon?: string
  label?: { at: [number, number, number], side: TagSide }
}

export type TagSide = 'up' | 'down' | 'left' | 'right'

const boxes: Box[] = [
  { id: 'plate', x: -0.45, y: 0.05, z: -0.22, w: 5.3, d: 3.1, h: 0.22, tone: 'plate' },
  { id: 'repository', x: 0, y: 1, z: 0, w: 1, d: 1, h: 1, tone: 'block', icon: 'i-lucide-database', label: { at: [0, 2, 0.5], side: 'left' } },
  { id: 'worktreeA', x: 1.7, y: 0.3, z: 0, w: 0.8, d: 0.8, h: 0.62, tone: 'block', icon: 'i-lucide-git-branch', label: { at: [1.7, 0.3, 0.62], side: 'up' } },
  { id: 'worktreeB', x: 1.7, y: 1.9, z: 0, w: 0.8, d: 0.8, h: 0.62, tone: 'block', icon: 'i-lucide-git-branch' },
  { id: 'environment', x: 3.2, y: 0.9, z: 0, w: 1.4, d: 1.4, h: 0.3, tone: 'env', label: { at: [4.6, 2.3, 0], side: 'down' } },
  { id: 'workspace', x: 3.4, y: 1.1, z: 0.3, w: 1, d: 1, h: 1.15, tone: 'accent', icon: 'i-lucide-terminal', label: { at: [4.4, 1.1, 0.9], side: 'right' } },
  { id: 'agent', x: 3.65, y: 1.35, z: 1.95, w: 0.5, d: 0.5, h: 0.5, tone: 'block', icon: 'i-lucide-bot', label: { at: [4.15, 1.35, 2.2], side: 'right' } },
]

/* Conveyors on the plate: Repository to both Worktrees, both Worktrees to the Environment. */
const conveyors: [number, number][][] = [
  [[1, 1.5], [1.35, 1.5], [1.35, 0.7], [1.7, 0.7]],
  [[1.35, 1.5], [1.35, 2.3], [1.7, 2.3]],
  [[2.5, 0.7], [2.85, 0.7], [2.85, 1.6], [3.2, 1.6]],
  [[2.5, 2.3], [2.85, 2.3], [2.85, 1.6]],
]

/** Formats points as an SVG `points` attribute, to one decimal. */
export function polygon(points: Point[]) {
  return points.map(p => `${p.x.toFixed(1)},${p.y.toFixed(1)}`).join(' ')
}

export const shapes = boxes.map((box) => {
  const { x, y, z, w, d, h } = box
  const top = z + h

  return {
    ...box,
    top: polygon([project(x, y, top), project(x + w, y, top), project(x + w, y + d, top), project(x, y + d, top)]),
    left: polygon([project(x, y + d, z), project(x + w, y + d, z), project(x + w, y + d, top), project(x, y + d, top)]),
    right: polygon([project(x + w, y, z), project(x + w, y + d, z), project(x + w, y + d, top), project(x + w, y, top)]),
    // Seams that read as stacked layers on the Environment slab.
    seams: box.tone === 'env'
      ? [0.33, 0.66].map(f => polygon([project(x, y + d, z + h * f), project(x + w, y + d, z + h * f), project(x + w, y, z + h * f)]))
      : [],
    center: project(x + w / 2, y + d / 2, top),
    size: Math.min(w, d),
  }
})

export const gridLines = (() => {
  const plate = boxes[0]
  const lines: string[] = []
  for (let gx = Math.ceil(plate.x); gx < plate.x + plate.w; gx += 0.5) {
    lines.push(polygon([project(gx, plate.y, 0), project(gx, plate.y + plate.d, 0)]))
  }
  for (let gy = Math.ceil(plate.y); gy < plate.y + plate.d; gy += 0.5) {
    lines.push(polygon([project(plate.x, gy, 0), project(plate.x + plate.w, gy, 0)]))
  }

  return lines
})()

export const conveyorPaths = conveyors.map(path => polygon(path.map(([x, y]) => project(x, y, 0))))

/* The agent drives the Workspace below it. */
export const tether = polygon([project(3.9, 1.6, 1.45), project(3.9, 1.6, 1.95)])

export const viewBox = (() => {
  const points = shapes.flatMap(s => [s.top, s.left, s.right].join(' ').split(' ').map((pair) => {
    const [px, py] = pair.split(',').map(Number)
    return { x: px, y: py }
  }))
  const pad = 16
  const minX = Math.min(...points.map(p => p.x)) - pad
  const maxX = Math.max(...points.map(p => p.x)) + pad
  const minY = Math.min(...points.map(p => p.y)) - pad * 2
  const maxY = Math.max(...points.map(p => p.y)) + pad * 2.5

  return { x: minX, y: minY, w: maxX - minX, h: maxY - minY }
})()

/* Drawing units as container widths, so the HTML overlay moves with the SVG blocks. */
function unitsToCqw(units: number) {
  return `${((units / viewBox.w) * 100).toFixed(3)}cqw`
}

/** Position of an illustration point as percentages of the drawing, for the HTML overlay. */
export function place(p: Point) {
  return {
    left: `${(((p.x - viewBox.x) / viewBox.w) * 100).toFixed(2)}%`,
    top: `${(((p.y - viewBox.y) / viewBox.h) * 100).toFixed(2)}%`,
  }
}

/** Icons laid flat on the top face of their block. */
export const decals = shapes.filter(s => s.icon).map(s => ({
  id: s.id,
  icon: s.icon!,
  tone: s.tone,
  style: {
    ...place(s.center),
    '--decal': unitsToCqw(s.size * A * 0.62),
  },
}))

/** Name tags beside their block; the text comes from the page's `blocks` frontmatter. */
export const tags = shapes.filter(s => s.label).map(s => ({
  id: s.id,
  side: s.label!.side,
  style: place(project(...s.label!.at)),
}))

export const stageStyle = {
  'aspectRatio': `${viewBox.w} / ${viewBox.h}`,
  '--rc-drop': unitsToCqw(28),
  '--rc-hover': unitsToCqw(7),
}

const order: HeroBlockId[] = ['plate', 'repository', 'worktreeA', 'worktreeB', 'environment', 'workspace', 'agent']

/** Animation delay of a block: blocks drop onto the plate one after another. */
export function delay(id: HeroBlockId) {
  return `${order.indexOf(id) * 90}ms`
}
