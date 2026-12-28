/*
 * Geometry of the blocks the scene builds: the parts of a block cut into triangles, merged
 * into one geometry per build with the attributes the growth, light, and ghost shaders read.
 */
import type { Paint, Part } from './layout'
import type { Vec3 } from './motion'

import * as THREE from 'three'

import { RoundedBoxGeometry } from 'three/addons/geometries/RoundedBoxGeometry.js'
import { mergeGeometries } from 'three/addons/utils/BufferGeometryUtils.js'

/** How finely curved parts are cut: up close for the central plot, coarse for the field. */
export interface Detail {
  radial: number
  round: number
  tubular: number
  tubeRadial: number
  /** Parts thinner than this are left out, since they would not show. */
  minSize: number
}

export const fine: Detail = { radial: 40, round: 3, tubular: 56, tubeRadial: 10, minSize: 0 }
export const coarse: Detail = { radial: 14, round: 1, tubular: 18, tubeRadial: 5, minSize: 0.07 }

/** One part of a build, and when it is built. */
export interface Piece {
  part: Part
  offset: Vec3
  /** When the part starts to grow. */
  start: number
  /** When the ghost of its block appears, and when the block is done. */
  ghost: number
  done: number
  /** Light along a connection: passes per second, pulses at a time, phase. */
  pulse: [number, number, number]
}

/** The vertices of a merged geometry that take one paint. */
export interface ColorRange {
  paint: Paint
  start: number
  count: number
}

const toVector3 = (p: Vec3) => new THREE.Vector3(p.x, p.y, p.z)

/**
 * Non-indexed geometry of a box, rounded box, or drum at the origin, cached by shape and size:
 * the field repeats the same few parts hundreds of times, and building a RoundedBoxGeometry is slow.
 * NOTICE: the cache lives as long as the page and is never disposed; it holds a few dozen shapes.
 */
const shapeCache = new Map<string, THREE.BufferGeometry>()

/**
 * The geometry of a part, placed at its position. Always non-indexed: RoundedBoxGeometry is not
 * indexed, and mergeGeometries needs all or none indexed.
 */
function cachedPartGeometry(part: Part, detail: Detail): THREE.BufferGeometry {
  // A tube is non-indexed already: its end caps are merged into it.
  if (part.shape === 'tube')
    return partGeometry(part, detail)
  const key = [part.shape, part.w, part.h, part.d, part.radius ?? '', part.axis ?? '', detail.radial, detail.round].join(':')
  let base = shapeCache.get(key)
  if (!base) {
    const made = partGeometry({ ...part, x: 0, y: 0, z: 0 }, detail)
    base = made.index ? made.toNonIndexed() : made
    if (base !== made)
      made.dispose()
    shapeCache.set(key, base)
  }
  return base.clone().translate(part.x, part.y, part.z)
}

function partGeometry(part: Part, detail: Detail): THREE.BufferGeometry {
  switch (part.shape) {
    case 'box':
      return new THREE.BoxGeometry(part.w, part.h, part.d).translate(part.x, part.y, part.z)
    case 'round': {
      const r = Math.min(part.radius ?? 0.1, part.w / 2 - 0.001, part.h / 2 - 0.001, part.d / 2 - 0.001)
      return new RoundedBoxGeometry(part.w, part.h, part.d, detail.round, Math.max(0.001, r)).translate(part.x, part.y, part.z)
    }
    case 'cylinder': {
      const g = new THREE.CylinderGeometry(part.w / 2, part.w / 2, part.h, detail.radial)
      if (part.axis === 'z')
        g.rotateX(Math.PI / 2)
      return g.translate(part.x, part.y, part.z)
    }
    case 'tube': {
      const [a, b, c, d] = part.curve!.map(toVector3)
      const radius = part.thickness ?? 0.07
      const tube = new THREE.TubeGeometry(new THREE.CubicBezierCurve3(a, b, c, d), detail.tubular, radius, detail.tubeRadial, false)
      return withEndCaps(tube, a, d, radius, detail.tubeRadial)
    }
  }
}

/**
 * Closes an open tube or arc with a ball at each end, so its ends read as rounded instead of hollow.
 * The result is non-indexed and keeps position, normal, and uv; each ball's uv.x is 0 at the start
 * and 1 at the end, so the growth shader, which reads uv.x as the distance along a tube, reveals a cap
 * together with its end. Disposes `open`.
 */
export function withEndCaps(open: THREE.BufferGeometry, start: THREE.Vector3, end: THREE.Vector3, radius: number, segments: number): THREE.BufferGeometry {
  const ball = (at: THREE.Vector3, u: number) => {
    // NOTICE: a full ball rather than a hemisphere: its hidden half sits inside the tube, and it needs no
    // orientation along the tangent at the end.
    const g = new THREE.SphereGeometry(radius, segments, Math.max(3, Math.ceil(segments / 2))).toNonIndexed().translate(at.x, at.y, at.z)
    const uv = g.attributes.uv
    for (let i = 0; i < uv.count; i++)
      uv.setX(i, u)
    return g
  }
  const body = open.index ? open.toNonIndexed() : open
  const caps = [ball(start, 0), ball(end, 1)]
  const merged = mergeGeometries([body, ...caps], false)!
  for (const g of new Set([open, body, ...caps]))
    g.dispose()
  return merged
}

/** The blueprint outline of a part: a crisp box for boxes, its rims for a drum. */
function partEdges(part: Part): THREE.BufferGeometry | null {
  if (part.shape === 'tube' || Math.min(part.w, part.h, part.d) < 0.1)
    return null
  const solid = part.shape === 'cylinder'
    ? new THREE.CylinderGeometry(part.w / 2, part.w / 2, part.h, 32)
    : new THREE.BoxGeometry(part.w, part.h, part.d)
  if (part.axis === 'z')
    solid.rotateX(Math.PI / 2)
  const edges = new THREE.EdgesGeometry(solid, 30).translate(part.x, part.y, part.z)
  solid.dispose()
  return edges
}

/** An attribute that holds the same value for each of `count` vertices. */
function constantAttribute(count: number, values: number[]): THREE.Float32BufferAttribute {
  const itemSize = values.length
  const array = new Float32Array(count * itemSize)
  if (itemSize === 1) {
    array.fill(values[0])
  }
  else {
    // NOTICE: a plain indexed loop; `Float32Array.set` per vertex was the hottest function in profiles.
    for (let i = 0, j = 0; i < count; i++) {
      for (let k = 0; k < itemSize; k++)
        array[j++] = values[k]
    }
  }
  return new THREE.Float32BufferAttribute(array, itemSize)
}

/**
 * Merges pieces into one geometry with the attributes the growth, light, and ghost shaders read.
 * Its `color` and `aGlowColor` start white; paint them through the returned ranges.
 */
export function piecesGeometry(pieces: Piece[], detail: Detail): { geometry: THREE.BufferGeometry, ranges: ColorRange[] } {
  const parts: THREE.BufferGeometry[] = []
  const ranges: ColorRange[] = []
  let vertices = 0
  for (const piece of pieces) {
    const { part, offset } = piece
    const g = cachedPartGeometry(part, detail).translate(offset.x, offset.y, offset.z)
    const n = g.attributes.position.count
    // Distance along a tube from its uv, or -1 for a part that grows out of the floor.
    const along = new Float32Array(n).fill(-1)
    if (part.shape === 'tube') {
      const uv = g.attributes.uv
      for (let i = 0; i < n; i++)
        along[i] = uv.getX(i)
    }
    g.deleteAttribute('uv')
    g.setAttribute('color', constantAttribute(n, [1, 1, 1]))
    g.setAttribute('aGlowColor', constantAttribute(n, [1, 1, 1]))
    g.setAttribute('aStart', constantAttribute(n, [piece.start]))
    g.setAttribute('aBase', constantAttribute(n, [offset.y + part.y - part.h / 2]))
    g.setAttribute('aCenter', constantAttribute(n, [offset.x + part.x, offset.z + part.z]))
    g.setAttribute('aAlong', new THREE.Float32BufferAttribute(along, 1))
    g.setAttribute('aGhost', constantAttribute(n, [piece.ghost, piece.done]))
    g.setAttribute('aPulse', constantAttribute(n, piece.pulse))
    ranges.push({ paint: part.paint, start: vertices, count: n })
    vertices += n
    parts.push(g)
  }
  const geometry = mergeGeometries(parts, false)!
  for (const g of parts)
    g.dispose()
  return { geometry, ranges }
}

/** Merges the blueprint outlines of pieces, with the attribute the ghost shader reads, or null when none has one. */
export function edgesGeometry(pieces: Piece[]): THREE.BufferGeometry | null {
  const lines: THREE.BufferGeometry[] = []
  for (const piece of pieces) {
    const g = partEdges(piece.part)
    if (!g)
      continue
    g.translate(piece.offset.x, piece.offset.y, piece.offset.z)
    g.setAttribute('aGhost', constantAttribute(g.attributes.position.count, [piece.ghost, piece.done]))
    lines.push(g)
  }
  if (lines.length === 0)
    return null
  const geometry = mergeGeometries(lines, false)
  for (const g of lines)
    g.dispose()
  return geometry
}
