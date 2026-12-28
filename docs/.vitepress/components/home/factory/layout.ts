/**
 * The landing page factory floor, as plain data. One plot of floor is one namespace holding
 * one rc setup. The scroll story builds the central plot one chapter at a time; the last
 * chapter builds a setup on every other plot, each laid out by a deterministic hash of its
 * position, so the field reads as many teams with different needs rather than one setup
 * copied. Neighbouring plots join into clusters that share one gateway, and the clusters are
 * bridged to each other. `scene.ts` draws it; nothing here touches the DOM or WebGL.
 *
 * Units are floor tiles; y is up. The camera looks from +x +z, so the +z face of a part reads
 * as its left face and the +x face as its right face.
 *
 * Two families of shape: storage and docks are hard (crisp boxes and drums), the things that
 * run (Workspaces, agents, Devices, the Environment layers) are rounded, and every connection
 * is a smooth tube that starts and ends on the edge of the blocks it joins.
 */

import type { Bezier, Vec3 } from './motion'

import { straight } from './motion'

/* Vocabulary: paints, parts, entities, and the chapters of the story. */

/** Colour keys; `scene.ts` maps them to the theme. */
export type Paint
  = | 'floor'
    | 'tile'
    | 'graphite'
    | 'ring'
    | 'mirror'
    | 'concrete'
    | 'idle'
    | 'link'
    | 'mount'
    | 'route'
    | 'cable'
    | 'bridge'
    | 'env0'
    | 'env1'
    | 'env2'
    | 'env3'
    | 'dark'
    | 'screen'
    | 'container'
    | 'flame'
    | 'gauge'
    | 'gate'
    | `runtime:${RuntimeId}`
    | `agent:${AgentId}`

export type Shape = 'box' | 'round' | 'cylinder' | 'tube'

/** One part of a block. Boxes and drums by their center and size; a tube by its curve. */
export interface Part {
  shape: Shape
  x: number
  y: number
  z: number
  w: number
  h: number
  d: number
  paint: Paint
  /** Corner radius of a rounded box. */
  radius?: number
  /** Axis of a drum: it stands on the floor unless it faces +z. */
  axis?: 'y' | 'z'
  curve?: Bezier
  /** Radius of a tube. */
  thickness?: number
}

/** Workspace runtimes on the floor, each with its own block colour. */
export const runtimes = {
  runc: { label: 'runc', color: '#f4f4f5' },
  gvisor: { label: 'gVisor', color: '#2dd4bf' },
  kata: { label: 'Kata', color: '#fbbf24' },
  windows: { label: 'Windows 11', color: '#60a5fa' },
} as const

export type RuntimeId = keyof typeof runtimes

/** Agents on the floor, each with its own colour, which its commits keep. */
export const agents = {
  coder: { label: 'coder', color: '#fb7185' },
  reviewer: { label: 'reviewer', color: '#a3e635' },
  tester: { label: 'tester', color: '#e879f9' },
} as const

export type AgentId = keyof typeof agents

const runtimeIds = Object.keys(runtimes) as RuntimeId[]
const agentIds = Object.keys(agents) as AgentId[]

/** Workspace features, each a module on the front face of its Workspace. */
export type FeatureId = 'docker' | 'gpu' | 'lxcfs'

const featureLabels: Record<FeatureId, string> = {
  docker: 'Docker',
  gpu: 'GPU',
  lxcfs: 'LXCFS',
}

/** The chapters of the scroll story, in order. The first is the hero. */
export const chapters = [
  'hero',
  'repository',
  'worktree',
  'environment',
  'workspace',
  'agent',
  'device',
  'features',
  'gateway',
  'field',
] as const

export type ChapterId = typeof chapters[number]

export type EntityKind
  = | 'repository'
    | 'worktree'
    | 'link'
    | 'environment'
    | 'workspace'
    | 'layers'
    | 'agent'
    | 'device'
    | 'feature'
    | 'gateway'
    | 'dock'
    | 'pool'

export interface Footprint {
  w: number
  d: number
  /** A drum: its footprint is a circle of diameter `w`. */
  round?: boolean
}

/** Light travelling inside a connection: `rate` passes per second (negative runs from the end to the start), `count` at a time. */
export interface Pulse {
  rate: number
  count: number
  phase?: number
}

export interface Entity {
  id: string
  kind: EntityKind
  /** The chapter that builds it, and the last chapter it stays in. */
  chapter: ChapterId
  until?: ChapterId
  /** The lane it belongs to, or null when the whole plot shares it. */
  lane: number | null
  /** Rest position: the center of its footprint, and the height it rests at. */
  at: Vec3
  /** Parts relative to `at`, from y = 0 up; a connection's tube is in plot coordinates. */
  parts: Part[]
  footprint: Footprint
  /** Build order within its chapter. */
  order: number
  /** The connection that must arrive before it is built. */
  after?: string
  /** The blocks a connection joins; null where it leaves the floor or meets another connection. */
  joins?: [string | null, string | null]
  pulse?: Pulse
  label?: string
  /** Top of the block, for its label and for what rests on it. */
  top: number
}

/** An agent of a field plot, drawn as one instance among many. */
export interface CrowdAgent {
  agent: AgentId
  /** Glide between stations beside Workspaces, or circle one Workspace with a swarm. */
  mode: 'glide' | 'swarm'
  /** Where it hovers, and the roof point of the Workspace its beam works on, per station. */
  stations: Vec3[]
  targets: Vec3[]
  k: number
  n: number
  radius: number
  phase: number
}

export interface FloorStats {
  repositories: number
  worktrees: number
  workspaces: number
  agents: number
}

/* Dimensions. */

/** Size of one plot of floor, and the distance between plot corners. */
export const plotSize = { x: 22, z: 14 }
const plotSpan = { x: 26, z: 18 }

const worktreeTop = 0.86
/** Heights of the commit bands around a Worktree drum. */
export const commitBands = [0.2, 0.4, 0.6]
const layersHeight = 0.28
/** Gap between a Workspace roof and its layers, so their faces never fight for depth. */
const layersGap = 0.012

/** Height of the connections that run along the floor. */
const tubeY = 0.08

/* Blocks: the parts of each kind, relative to its rest position, with its footprint and top. */

interface Block {
  parts: Part[]
  footprint: Footprint
  top: number
}

function cylinder(y: number, diameter: number, h: number, paint: Paint): Part {
  return { shape: 'cylinder', x: 0, y, z: 0, w: diameter, h, d: diameter, paint }
}

function round(x: number, y: number, z: number, w: number, h: number, d: number, paint: Paint, radius: number): Part {
  return { shape: 'round', x, y, z, w, h, d, paint, radius }
}

function box(x: number, y: number, z: number, w: number, h: number, d: number, paint: Paint): Part {
  return { shape: 'box', x, y, z, w, h, d, paint }
}

function tube(curve: Bezier, paint: Paint, thickness = 0.07): Part {
  return { shape: 'tube', x: 0, y: 0, z: 0, w: 0, h: 0, d: 0, paint, curve, thickness }
}

/** A Repository: a drum with growth rings, the history every Worktree inherits. */
function repositoryBlock(scale = 1): Block {
  const s = scale
  return {
    parts: [
      cylinder(0.8 * s, 2.5 * s, 1.6 * s, 'graphite'),
      ...[0.4, 0.8, 1.2].map(y => cylinder(y * s, 2.58 * s, 0.06, 'ring')),
      cylinder(1.64 * s, 1.7 * s, 0.08, 'mirror'),
    ],
    footprint: { w: 2.5 * s, d: 2.5 * s, round: true },
    top: 1.68 * s,
  }
}

/** A Worktree: a smaller drum of the same material, cloned from the Repository, with empty bands its commits light. */
function worktreeBlock(scale = 1): Block {
  const s = scale
  return {
    parts: [
      cylinder(0.4, 1.2 * s, 0.8, 'graphite'),
      ...commitBands.map(y => cylinder(y, 1.25 * s, 0.07, 'ring')),
      cylinder(0.83, 0.8 * s, 0.06, 'mirror'),
    ],
    footprint: { w: 1.2 * s, d: 1.2 * s, round: true },
    top: worktreeTop,
  }
}

function environmentBlock(): Block {
  return {
    parts: (['env3', 'env2', 'env1', 'env0'] as const).map((paint, n) =>
      round(0, 0.13 + n * 0.28, 0, 1.7 - n * 0.15, 0.26, 1.7 - n * 0.15, paint, 0.08),
    ),
    footprint: { w: 1.7, d: 1.7 },
    top: 1.12,
  }
}

/** A Workspace of `size` on a concrete base; the base widens its footprint. */
function workspaceBlock(runtime: RuntimeId | 'idle', size = 1.4, height = 1): Block {
  const paint: Paint = runtime === 'idle' ? 'idle' : `runtime:${runtime}`
  return {
    parts: [
      round(0, 0.05, 0, size + 0.3, 0.1, size + 0.3, 'concrete', 0.04),
      round(0, 0.1 + height / 2, 0, size, height, size, paint, 0.16),
      round(-size * 0.18, 0.35, size / 2, size * 0.3, 0.1, 0.05, 'dark', 0.025),
      round(size / 2, 0.35, size * 0.18, 0.05, 0.1, size * 0.22, 'dark', 0.025),
    ],
    footprint: { w: size + 0.3, d: size + 0.3 },
    top: height + 0.1,
  }
}

/** The Environment's layers, as a cap on the roof of a Workspace. */
function layersBlock(size = 1.4): Block {
  return {
    parts: (['env3', 'env2', 'env1', 'env0'] as const).map((paint, n) =>
      round(0, 0.035 + n * 0.07, 0, size - 0.06 - n * 0.04, 0.07, size - 0.06 - n * 0.04, paint, 0.03),
    ),
    footprint: { w: size, d: size },
    top: layersHeight,
  }
}

export function agentParts(agent: AgentId): Part[] {
  return [
    round(0, 0.22, 0, 0.44, 0.44, 0.44, `agent:${agent}`, 0.14),
    round(0, 0.27, 0.21, 0.3, 0.09, 0.04, 'dark', 0.03),
    round(0.21, 0.27, 0, 0.04, 0.09, 0.3, 'dark', 0.03),
    cylinder(0.5, 0.05, 0.16, 'dark'),
    cylinder(0.6, 0.11, 0.06, `agent:${agent}`),
  ]
}

function agentBlock(agent: AgentId): Block {
  return {
    parts: agentParts(agent),
    footprint: { w: 0.44, d: 0.44 },
    top: 0.66,
  }
}

function deviceBlock(): Block {
  return {
    parts: [
      round(0, 0.04, 0, 0.9, 0.08, 1.2, 'concrete', 0.03),
      round(0, 0.83, 0, 0.32, 1.5, 0.86, 'dark', 0.1),
    ],
    footprint: { w: 0.9, d: 1.2 },
    top: 1.6,
  }
}

/** A feature module; its footprint depth is how far it stands out from the Workspace face. */
function featureBlock(feature: FeatureId): Block {
  switch (feature) {
    case 'docker':
      // Containers stacked like freight, with a dark rib along each.
      return {
        parts: [0.14, 0.38, 0.62].flatMap((y, n) => [
          round(n === 1 ? 0.06 : 0, y, 0, 0.56, 0.22, 0.3, 'container', 0.04),
          box(n === 1 ? 0.06 : 0, y, 0.151, 0.46, 0.04, 0.01, 'dark'),
        ]),
        footprint: { w: 0.72, d: 0.3 },
        top: 0.74,
      }
    case 'gpu':
      // A card with two fans and a hot edge.
      return {
        parts: [
          round(0, 0.42, 0, 0.72, 0.6, 0.16, 'graphite', 0.05),
          { ...cylinder(0.42, 0.24, 0.04, 'dark'), x: -0.17, z: 0.09, axis: 'z' },
          { ...cylinder(0.42, 0.24, 0.04, 'dark'), x: 0.17, z: 0.09, axis: 'z' },
          box(0, 0.76, 0, 0.62, 0.06, 0.17, 'flame'),
        ],
        footprint: { w: 0.72, d: 0.16 },
        top: 0.8,
      }
    case 'lxcfs':
      // A gauge panel: the Workspace reads its own memory, CPU, and uptime.
      return {
        parts: [
          round(0, 0.4, 0, 0.62, 0.62, 0.1, 'dark', 0.05),
          ...[[-0.17, 0.2], [0, 0.34], [0.17, 0.26]].map(([x, h]) => box(x, 0.2 + h / 2, 0.055, 0.1, h, 0.02, 'gauge')),
        ],
        footprint: { w: 0.72, d: 0.1 },
        top: 0.72,
      }
  }
}

/**
 * The gateway: a round hub. Its mTLS rings turn around it in `scene.ts`. `top` is where its
 * label sits, above the rings.
 */
function gatewayBlock(scale = 1, top = 1.6): Block {
  const s = scale
  return {
    parts: [
      cylinder(0.1, 2.4 * s, 0.2, 'concrete'),
      cylinder(0.1 + 0.45 * s, 1.6 * s, 0.9 * s, 'gate'),
      cylinder(0.1 + 0.99 * s, 1.1 * s, 0.18 * s, 'env0'),
    ],
    footprint: { w: 2.4 * s, d: 2.4 * s, round: true },
    top,
  }
}

/** Height of the top of a gateway hub of this scale, where bridges leave it. */
function gatewayCap(scale = 1) {
  return 0.1 + 1.08 * scale
}

/** A dock at the edge of a namespace, where its routes leave for the cluster's gateway. */
function dockBlock(): Block {
  return {
    parts: [
      box(0, 0.12, 0, 0.9, 0.24, 1.8, 'concrete'),
      box(0, 0.26, 0, 0.5, 0.04, 1.4, 'gate'),
    ],
    footprint: { w: 0.9, d: 1.8 },
    top: 0.28,
  }
}

/** The tray of a warm pool, under its rows of ready Workspaces. */
function poolBlock(width: number): Block {
  return {
    parts: [round(0, 0.03, 0, width, 0.06, 7.4, 'concrete', 0.2)],
    footprint: { w: width, d: 7.4 },
    top: 0.06,
  }
}

/* Connections: ports on the edge of a block, the curve between two ports, and the tube along it. */

interface Anchor {
  at: Vec3
  footprint: Footprint
}

/** How far inside an edge a port sits, so the open end of a tube is hidden in the block. */
const portInset = 0.03

/**
 * The point on the edge of `a` that faces `toward`, and the outward direction there.
 * `slide` moves it along that edge, so several connections on one edge stay apart.
 */
function portOf(a: Anchor, toward: { x: number, z: number }, slide = 0, y = tubeY): { p: Vec3, n: { x: number, z: number } } {
  const dx = toward.x - a.at.x
  const dz = toward.z - a.at.z
  if (a.footprint.round) {
    const r = a.footprint.w / 2
    const angle = Math.atan2(dz, dx) + slide / r
    const n = { x: Math.cos(angle), z: Math.sin(angle) }
    return { p: { x: a.at.x + n.x * (r - portInset), y, z: a.at.z + n.z * (r - portInset) }, n }
  }
  const hw = a.footprint.w / 2
  const hd = a.footprint.d / 2
  if (Math.abs(dx) / hw >= Math.abs(dz) / hd) {
    const sx = Math.sign(dx) || 1
    const z = a.at.z + Math.max(-hd * 0.75, Math.min(hd * 0.75, slide))
    return { p: { x: a.at.x + sx * (hw - portInset), y, z }, n: { x: sx, z: 0 } }
  }
  const sz = Math.sign(dz) || 1
  const x = a.at.x + Math.max(-hw * 0.75, Math.min(hw * 0.75, slide))
  return { p: { x, y, z: a.at.z + sz * (hd - portInset) }, n: { x: 0, z: sz } }
}

/** A smooth connection from the edge of `a` to the edge of `b`, leaving and arriving square to each edge. */
function wireCurve(a: Anchor, b: Anchor, slideA = 0, slideB = 0, y = tubeY): Bezier {
  const pa = portOf(a, b.at, slideA, y)
  const pb = portOf(b, a.at, slideB, y)
  const dist = Math.hypot(pb.p.x - pa.p.x, pb.p.z - pa.p.z)
  const k = Math.max(0.25, Math.min(4, dist * 0.42))
  return [
    pa.p,
    { x: pa.p.x + pa.n.x * k, y, z: pa.p.z + pa.n.z * k },
    { x: pb.p.x + pb.n.x * k, y, z: pb.p.z + pb.n.z * k },
    pb.p,
  ]
}

interface LinkOptions {
  chapter?: ChapterId
  until?: ChapterId
  lane?: number | null
  order?: number
  thickness?: number
  pulse?: Pulse
  after?: string
}

function linkEntity(id: string, curve: Bezier, paint: Paint, joins: [string | null, string | null], o: LinkOptions = {}): Entity {
  return {
    id,
    kind: 'link',
    chapter: o.chapter ?? 'field',
    until: o.until,
    lane: o.lane ?? null,
    at: { x: 0, y: 0, z: 0 },
    parts: [tube(curve, paint, o.thickness)],
    footprint: { w: 0, d: 0 },
    order: o.order ?? 0,
    joins,
    pulse: o.pulse,
    top: 0,
    after: o.after,
  }
}

const pulses = {
  mount: { rate: 0.32, count: 1 },
  route: { rate: 0.55, count: 1 },
  rail: { rate: 0.4, count: 2 },
  frames: { rate: -0.9, count: 2 },
  client: { rate: 0.7, count: 1 },
  bridge: { rate: 0.28, count: 2 },
} satisfies Record<string, Pulse>

/** An entity with every point it occupies moved by `move`: its rest position, or the curve of a connection. */
export function moveEntity(e: Entity, move: (v: Vec3) => Vec3): Entity {
  return e.kind === 'link'
    ? { ...e, parts: e.parts.map(part => ({ ...part, curve: part.curve!.map(move) as Bezier })) }
    : { ...e, at: move(e.at) }
}

/* Workspace roofs: where agents hover, and where the Environment's rail drops its layers. */

/** Height of the top of a Workspace's layers. */
function roofY(ws: { top: number }): number {
  return ws.top + layersGap + layersHeight
}

function roofOf(ws: Entity): Vec3 {
  return { x: ws.at.x, y: roofY(ws), z: ws.at.z }
}

/** Where an agent hovers while it works on a Workspace, and the roof point its beam lands on. */
export function stationOf(ws: Anchor & { top: number }, size: number): { station: Vec3, target: Vec3 } {
  const roof = roofY(ws)
  // Out past the corner and well above the roof, so an agent reads as hovering beside the
  // Workspace it works through rather than standing on it.
  const off = size / 2 + 0.55
  return {
    station: { x: ws.at.x + off, y: roof + 1.05, z: ws.at.z + off },
    target: { x: ws.at.x + size * 0.15, y: roof, z: ws.at.z + size * 0.15 },
  }
}

/**
 * Where a visiting agent hovers at a Workspace: in front of its +x face and higher than the
 * Workspace's own agent, so a glide in passes over that agent instead of through it.
 */
export function visitorStationOf(ws: Anchor & { top: number }, size: number): { station: Vec3, target: Vec3 } {
  const own = stationOf(ws, size)
  return {
    station: { x: ws.at.x + size / 2 + 0.8, y: own.station.y + 0.6, z: ws.at.z - 0.35 },
    target: { x: ws.at.x + size * 0.15, y: own.target.y, z: ws.at.z - size * 0.15 },
  }
}

interface RailOptions {
  chapter?: ChapterId
  order: number
  sizeOf: (ws: Entity) => number
  idOf: (n: number) => string
  /** Id of the layers each drop lands on. */
  layersOf: (ws: Entity) => string
  /**
   * In the story, each drop belongs to its Workspace's lane and builds after it, at this order.
   * Without it a drop is shared by the plot and builds right after the rail.
   */
  dropOrder?: (ws: Entity) => number
}

/**
 * The overhead rail that carries an Environment's layers to a column of Workspaces: it rises
 * from the Environment, runs behind the roofs, and drops onto each one.
 */
function railLinks(env: Entity, wss: Entity[], o: RailOptions): Entity[] {
  const sorted = [...wss].sort((a, c) => a.at.z - c.at.z)
  const size = o.sizeOf(sorted[0])
  const x = sorted[0].at.x - size / 2 - 0.25
  const y = sorted[0].top + layersHeight + 0.55
  const first = { x, y, z: sorted[0].at.z }
  const last = { x, y, z: sorted.at(-1)!.at.z }
  const envTop = { x: env.at.x - 0.2, y: env.top - 0.02, z: env.at.z }
  const rail = { chapter: o.chapter, thickness: 0.055, pulse: pulses.rail }
  const links: Entity[] = []
  let n = 0
  const rise: Bezier = [
    envTop,
    { ...envTop, y },
    { ...first, z: first.z - Math.abs(first.z - envTop.z) * 0.6 },
    first,
  ]
  links.push(linkEntity(o.idOf(n++), rise, 'env2', [env.id, null], { ...rail, order: o.order }))
  if (sorted.length > 1)
    links.push(linkEntity(o.idOf(n++), straight(first, last), 'env2', [null, null], { ...rail, order: o.order + 0.5 }))
  sorted.forEach((ws, k) => {
    const roof = roofOf(ws)
    const s = o.sizeOf(ws)
    const drop: Bezier = [
      { x, y, z: ws.at.z },
      { x: x + 0.3, y, z: ws.at.z },
      { x: ws.at.x - s * 0.25, y: roof.y + 0.3, z: ws.at.z },
      { x: ws.at.x - s * 0.25, y: roof.y - 0.02, z: ws.at.z },
    ]
    links.push(linkEntity(o.idOf(n++), drop, 'env2', [null, o.layersOf(ws)], {
      chapter: o.chapter,
      lane: o.dropOrder ? ws.lane : null,
      order: o.dropOrder ? o.dropOrder(ws) : o.order + 1 + k * 0.3,
      thickness: 0.045,
      after: o.dropOrder ? ws.id : undefined,
    }))
  })
  return links
}

/* The central plot: the setup the story builds, one chapter at a time. */

export interface LaneSpec {
  runtime: RuntimeId
  agent: AgentId | null
  /** Lanes whose Workspaces the agent works on, its own first. */
  visits: number[]
  feature: FeatureId | null
  branch: string
}

/**
 * The setup the story builds on the central plot. Each feature sits on the runtime the docs
 * recommend for it: LXCFS on runc, a GPU on gVisor through nvproxy, and Docker in a Kata
 * microVM.
 */
export const centralLanes: LaneSpec[] = [
  { runtime: 'runc', agent: 'coder', visits: [0], feature: 'lxcfs', branch: 'feat/login' },
  { runtime: 'gvisor', agent: 'reviewer', visits: [1, 0], feature: 'gpu', branch: 'review/login' },
  { runtime: 'kata', agent: 'tester', visits: [2, 3], feature: 'docker', branch: 'test/ios' },
  { runtime: 'windows', agent: null, visits: [], feature: null, branch: 'fix/installer' },
]

/** Lanes of the central plot, and where each of its blocks sits. */
export const central = {
  laneZ: (k: number) => 3 + k * 2.9,
  repository: { x: 3, z: 7.35 },
  worktreeX: 7.5,
  workspaceX: 12,
  workspaceSize: 1.4,
  environment: { x: 12, z: 0.95 },
  device: { x: 15.6, z: 13.1, lane: 2 },
  gateway: { x: 19.2, z: 7.35 },
  /** Clients outside the plot, the lane each reaches, and their label. */
  clients: [
    { z: 3, lane: 0, label: 'E2B SDK' },
    { z: 7.35, lane: 1, label: 'OpenSandbox SDK' },
    { z: 11.7, lane: 3, label: 'SSH' },
  ],
}

interface Placement {
  id: string
  kind: EntityKind
  chapter: ChapterId
  lane: number | null
  at: Vec3
  order: number
  after?: string
  label?: string
}

/** A block of the central plot. */
function centralEntity(p: Placement, block: Block): Entity {
  return {
    id: p.id,
    kind: p.kind,
    chapter: p.chapter,
    lane: p.lane,
    at: p.at,
    ...block,
    order: p.order,
    after: p.after,
    label: p.label,
  }
}

/** Every block of the central plot, in plot coordinates, tagged with the chapter that builds it. */
export function planCentral(): Entity[] {
  const c = central
  const entities: Entity[] = []
  const repo = centralEntity({
    id: 'repository',
    kind: 'repository',
    chapter: 'repository',
    lane: null,
    at: { x: c.repository.x, y: 0, z: c.repository.z },
    order: 0,
  }, repositoryBlock())
  entities.push(repo)

  // Every connection is built before the block it leads to, so a block grows where its line arrives.
  const worktrees = centralLanes.map((lane, k) => centralEntity({
    id: `worktree-${k}`,
    kind: 'worktree',
    chapter: 'worktree',
    lane: k,
    at: { x: c.worktreeX, y: 0, z: c.laneZ(k) },
    order: k * 2 + 1,
    after: `lineage-${k}`,
    label: lane.branch,
  }, worktreeBlock()))
  worktrees.forEach((wt, k) => {
    entities.push(linkEntity(`lineage-${k}`, wireCurve(repo, wt), 'link', [repo.id, wt.id], { chapter: 'worktree', lane: k, order: k * 2 }))
    entities.push(wt)
  })

  const env = centralEntity({
    id: 'environment',
    kind: 'environment',
    chapter: 'environment',
    lane: null,
    at: { x: c.environment.x, y: 0, z: c.environment.z },
    order: 0,
  }, environmentBlock())
  entities.push(env)

  const size = c.workspaceSize
  const body = (ws: Entity) => ({ at: ws.at, footprint: { w: size, d: size } })
  const workspaces = centralLanes.map((lane, k) => centralEntity({
    id: `workspace-${k}`,
    kind: 'workspace',
    chapter: 'workspace',
    lane: k,
    at: { x: c.workspaceX, y: 0, z: c.laneZ(k) },
    order: k * 3 + 1,
    after: `mount-${k}`,
    label: runtimes[lane.runtime].label,
  }, workspaceBlock(lane.runtime, size)))
  workspaces.forEach((ws, k) => {
    entities.push(linkEntity(`mount-${k}`, wireCurve(worktrees[k], body(ws)), 'mount', [worktrees[k].id, ws.id], { chapter: 'workspace', lane: k, order: k * 3, thickness: 0.09, pulse: pulses.mount }))
    entities.push(ws)
    entities.push(centralEntity({
      id: `layers-${k}`,
      kind: 'layers',
      chapter: 'workspace',
      lane: k,
      at: { x: ws.at.x, y: ws.top + layersGap, z: ws.at.z },
      order: k * 3 + 2,
    }, layersBlock(size)))
  })
  // The rail runs out first; each drop follows its Workspace up, and the layers follow the drop down.
  const rails = railLinks(env, workspaces, {
    chapter: 'workspace',
    order: 0,
    sizeOf: () => size,
    idOf: n => `rail-${n}`,
    layersOf: ws => `layers-${ws.lane}`,
    dropOrder: ws => ws.lane! * 3 + 1.5,
  })
  for (const drop of rails.filter(r => r.after))
    entities.find(e => e.id === `layers-${drop.lane}`)!.after = drop.id
  entities.push(...rails)

  centralLanes.forEach((lane, k) => {
    if (!lane.agent)
      return
    entities.push(centralEntity({
      id: `agent-${k}`,
      kind: 'agent',
      chapter: 'agent',
      lane: k,
      at: stationOf(workspaces[lane.visits[0]], size).station,
      order: k,
      label: agents[lane.agent].label,
    }, agentBlock(lane.agent)))
  })

  // One Workspace can start several Devices; two iOS Simulators hang off the same Workspace.
  const device = c.device
  const host = workspaces[device.lane]
  ;[{ x: device.x, z: device.z }, { x: device.x + 1.6, z: device.z - 0.15 }].forEach((spot, n) => {
    const id = n === 0 ? 'device' : `device-${n}`
    const cable = n === 0 ? 'cable' : `cable-${n}`
    const simulator = centralEntity({
      id,
      kind: 'device',
      chapter: 'device',
      lane: device.lane,
      at: { x: spot.x, y: 0, z: spot.z },
      order: 1 + n * 2,
      after: cable,
      label: n === 0 ? 'iOS Simulator' : undefined,
    }, deviceBlock())
    entities.push(linkEntity(cable, wireCurve(body(host), simulator, -0.4 + n * 0.3), 'cable', [host.id, id], { chapter: 'device', lane: device.lane, order: n * 2, thickness: 0.06, pulse: pulses.frames }))
    entities.push(simulator)
  })

  centralLanes.forEach((lane, k) => {
    if (!lane.feature)
      return
    const feature = featureBlock(lane.feature)
    const ws = workspaces[k]
    entities.push(centralEntity({
      id: `feature-${k}`,
      kind: 'feature',
      chapter: 'features',
      lane: k,
      at: { x: ws.at.x + 0.15, y: 0.1, z: ws.at.z + size / 2 + feature.footprint.d / 2 + 0.01 },
      order: k,
      label: featureLabels[lane.feature],
    }, feature))
  })

  const gate = centralEntity({
    id: 'gateway',
    kind: 'gateway',
    chapter: 'gateway',
    lane: null,
    at: { x: c.gateway.x, y: 0, z: c.gateway.z },
    order: 2,
    after: 'client-1',
    label: 'Gateway',
  }, gatewayBlock())
  entities.push(gate)
  // Clients come in first, the hub builds where they meet, then routes go out to the Workspaces.
  c.clients.forEach((client, n) => {
    const source = { at: { x: plotSize.x + 2.2, y: 0, z: client.z }, footprint: { w: 0.01, d: 0.01 } }
    entities.push(linkEntity(`client-${n}`, wireCurve(source, gate, 0, (n - 1) * 0.5), 'route', [null, gate.id], { chapter: 'gateway', until: 'gateway', lane: client.lane, order: n * 0.2, thickness: 0.06, pulse: pulses.client }))
  })
  workspaces.forEach((ws, k) => {
    entities.push(linkEntity(`route-${k}`, wireCurve(gate, body(ws), 0, -0.35), 'route', [gate.id, ws.id], { chapter: 'gateway', lane: k, order: 3 + k * 0.3, thickness: 0.06, pulse: pulses.route }))
  })
  return entities
}

/* Field plots: every other plot gets a setup laid out from a hash of its position. */

export const layouts = [
  'pipeline',
  'ring',
  'swarm',
  'multi',
  'columns',
  'fanin',
  'gpu',
  'lab',
  'warmpool',
  'fleet',
  'builders',
  'twin',
  'sweep',
  'staircase',
  'platform',
  'crescent',
] as const

export type Layout = typeof layouts[number]

export interface Plot {
  entities: Entity[]
  crowd: CrowdAgent[]
  stats: FloorStats
  layout: Layout
}

/** A seeded pseudo-random sequence (mulberry32), so the field looks the same on every load. */
export function seeded(i: number, j: number): () => number {
  let a = (Math.imul(i + 101, 73856093) ^ Math.imul(j + 211, 19349663)) >>> 0
  return () => {
    a = (a + 0x6D2B79F5) >>> 0
    let t = a
    t = Math.imul(t ^ (t >>> 15), t | 1)
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61)
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296
  }
}

type Random = () => number

const pick = <T>(rng: Random, items: readonly T[]): T => items[Math.floor(rng() * items.length)]
const between = (rng: Random, lo: number, hi: number) => lo + Math.floor(rng() * (hi - lo + 1))

/** A plot under construction. Ids and build orders come from the number of entities so far. */
interface Builder {
  rng: Random
  entities: Entity[]
  crowd: CrowdAgent[]
  /** Workspaces that route out of the namespace. */
  exits: Entity[]
  /** Body size of each Workspace, without its base, by id. */
  sizes: Map<string, number>
  stats: FloorStats
}

/** A block of a field plot. */
function fieldEntity(id: string, kind: EntityKind, at: Vec3, block: Block, order: number): Entity {
  return {
    id,
    kind,
    chapter: 'field',
    lane: null,
    at,
    parts: block.parts,
    footprint: block.footprint,
    order,
    top: block.top,
  }
}

function put(b: Builder, kind: EntityKind, x: number, z: number, block: Block, y = 0): Entity {
  const e = fieldEntity(`${kind}-${b.entities.length}`, kind, { x, y, z }, block, b.entities.length)
  b.entities.push(e)
  return e
}

/** What a connection meets: a Workspace's body rather than its wider base. */
function anchorIn(b: Builder, e: Entity): Anchor {
  const size = b.sizes.get(e.id)
  return size === undefined ? e : { at: e.at, footprint: { w: size, d: size } }
}

interface WireOptions {
  slideA?: number
  slideB?: number
  thickness?: number
  pulse?: Pulse
}

function wire(b: Builder, from: Entity, to: Entity, paint: Paint, o: WireOptions = {}) {
  const curve = wireCurve(anchorIn(b, from), anchorIn(b, to), o.slideA, o.slideB)
  b.entities.push(linkEntity(`link-${b.entities.length}`, curve, paint, [from.id, to.id], { order: b.entities.length, thickness: o.thickness, pulse: o.pulse }))
}

const mountWire = { thickness: 0.07, pulse: pulses.mount }

/* Field plots: blocks and agents. */

function repository(b: Builder, x: number, z: number, scale = 1): Entity {
  b.stats.repositories++
  return put(b, 'repository', x, z, repositoryBlock(scale))
}

function worktree(b: Builder, x: number, z: number, scale = 1): Entity {
  b.stats.worktrees++
  return put(b, 'worktree', x, z, worktreeBlock(scale))
}

interface WorkspaceOptions {
  size?: number
  height?: number
  /** A random runtime when unset. */
  runtime?: RuntimeId | 'idle'
  feature?: FeatureId
}

/** A Workspace with its layers on the roof, and its feature on the front when it has one. */
function workspace(b: Builder, x: number, z: number, o: WorkspaceOptions = {}): Entity {
  const size = o.size ?? 1.2
  const height = o.height ?? 0.9
  const ws = put(b, 'workspace', x, z, workspaceBlock(o.runtime ?? pick(b.rng, runtimeIds), size, height))
  b.sizes.set(ws.id, size)
  // `rail` finds a Workspace's layers as the entity right after it.
  put(b, 'layers', x, z, layersBlock(size), ws.top + layersGap)
  if (o.feature) {
    const feature = featureBlock(o.feature)
    put(b, 'feature', x + 0.1, z + size / 2 + feature.footprint.d / 2 + 0.01, feature, 0.1)
  }
  b.stats.workspaces++
  return ws
}

interface LaneOptions extends WorkspaceOptions {
  /** Scale of the Worktree drum. */
  scale?: number
  /** Radius of the lineage tube from the Repository. */
  link?: number
  /** Radius of the mount tube into the Workspace. */
  mount?: number
}

/** One lane: a Worktree cloned from `repo` at `wt`, mounted into a new Workspace at `ws`. */
function addLane(b: Builder, repo: Entity, wt: { x: number, z: number }, ws: { x: number, z: number }, o: LaneOptions = {}): Entity {
  const tree = worktree(b, wt.x, wt.z, o.scale)
  wire(b, repo, tree, 'link', { thickness: o.link })
  const space = workspace(b, ws.x, ws.z, o)
  wire(b, tree, space, 'mount', { ...mountWire, thickness: o.mount ?? mountWire.thickness })
  return space
}

function environment(b: Builder, x: number, z: number): Entity {
  return put(b, 'environment', x, z, environmentBlock())
}

function device(b: Builder, x: number, z: number): Entity {
  return put(b, 'device', x, z, deviceBlock())
}

function rail(b: Builder, env: Entity, wss: Entity[]) {
  const order = b.entities.length
  b.entities.push(...railLinks(env, wss, {
    order,
    sizeOf: ws => b.sizes.get(ws.id)!,
    idOf: n => `rail-${order}-${n}`,
    layersOf: ws => b.entities[b.entities.indexOf(ws) + 1].id,
  }))
}

/** An agent that works on these Workspaces in turn. */
function glider(b: Builder, wss: Entity[], agent = pick(b.rng, agentIds)): CrowdAgent {
  const spots = wss.map(ws => stationOf(ws, b.sizes.get(ws.id)!))
  const a: CrowdAgent = {
    agent,
    mode: 'glide',
    stations: spots.map(s => s.station),
    targets: spots.map(s => s.target),
    k: 0,
    n: 1,
    radius: 0,
    phase: b.rng() * 8,
  }
  b.crowd.push(a)
  b.stats.agents++
  return a
}

/** Gives each of these Workspaces an agent of its own, each with this chance. */
function gliders(b: Builder, wss: Entity[], chance: number) {
  for (const ws of wss) {
    if (b.rng() < chance)
      glider(b, [ws])
  }
}

function swarmOf(b: Builder, ws: Entity, count: number) {
  const roof = roofOf(ws)
  for (let k = 0; k < count; k++) {
    b.crowd.push({
      agent: pick(b.rng, agentIds),
      mode: 'swarm',
      stations: [roof],
      targets: [roof],
      k,
      n: count,
      radius: (b.sizes.get(ws.id) ?? 1.2) * 0.9,
      phase: 0,
    })
    b.stats.agents++
  }
}

/* Field plots: the layouts. Each sets `b.exits` to the Workspaces that route out. */

/** Lanes from one or two Repositories through Worktrees to Workspaces, like the central plot. */
function pipeline(b: Builder, o: { feature?: FeatureId, runtime?: RuntimeId, lanes?: [number, number] } = {}) {
  const rng = b.rng
  const [lo, hi] = o.lanes ?? [2, 5]
  const lanes = between(rng, lo, hi)
  const repos = lanes >= 4 && rng() < 0.5 ? 2 : 1
  const zOf = (k: number) => 2.2 + (k + 0.5) * (10.6 / lanes)
  const wss: Entity[] = []
  for (let r = 0; r < repos; r++) {
    const mine = Array.from({ length: lanes }, (_, k) => k).filter(k => Math.floor((k * repos) / lanes) === r)
    const rz = mine.reduce((s, k) => s + zOf(k), 0) / mine.length
    const repo = repository(b, 2.8, rz, repos > 1 ? 0.7 : 1)
    for (const k of mine)
      wss.push(addLane(b, repo, { x: 7.4, z: zOf(k) }, { x: 12, z: zOf(k) }, { runtime: o.runtime, feature: o.feature }))
  }
  rail(b, environment(b, 12, 0.95), wss)
  for (const ws of wss) {
    if (rng() < 0.75)
      glider(b, rng() < 0.3 && wss.length > 1 ? [ws, pick(rng, wss.filter(w => w !== ws))] : [ws])
  }
  b.exits = wss
}

/** Worktrees in a ring (or an arc) around one Repository, and their Workspaces outside them. */
function ringOf(b: Builder, cx: number, cz: number, n: number, inner: number, outer: number, o: { scale?: number, size?: number, from?: number, to?: number } = {}): Entity[] {
  const repo = repository(b, cx, cz, o.scale ?? 0.85)
  const from = o.from ?? b.rng() * Math.PI
  const full = o.to === undefined
  const span = full ? Math.PI * 2 : o.to! - from
  const wss: Entity[] = []
  for (let k = 0; k < n; k++) {
    const a = from + (full ? k / n : k / Math.max(1, n - 1)) * span
    wss.push(addLane(
      b,
      repo,
      { x: cx + Math.cos(a) * inner, z: cz + Math.sin(a) * inner * 0.9 },
      { x: cx + Math.cos(a) * outer, z: cz + Math.sin(a) * outer * 0.88 },
      { scale: 0.8, link: 0.05, mount: 0.06, size: o.size ?? 1, height: 0.8 },
    ))
  }
  return wss
}

function ring(b: Builder) {
  const wss = ringOf(b, 8.6, 7, between(b.rng, 6, 10), 2.9, 5.3)
  gliders(b, wss, 0.6)
  b.exits = wss.filter(ws => ws.at.x > 10.5).slice(0, 4)
}

function crescent(b: Builder) {
  const wss = ringOf(b, 4.4, 7, between(b.rng, 5, 6), 3.6, 6.4, { scale: 0.9, from: -1.1, to: 1.1 })
  gliders(b, wss, 0.7)
  b.exits = [...wss].sort((a, c) => Math.abs(a.at.z - 7) - Math.abs(c.at.z - 7)).slice(0, 3)
}

function twin(b: Builder) {
  const left = ringOf(b, 5.4, 7, between(b.rng, 4, 6), 1.9, 3.5, { scale: 0.6, size: 0.8, from: Math.PI / 6 })
  const right = ringOf(b, 14.2, 7, between(b.rng, 4, 6), 1.9, 3.5, { scale: 0.6, size: 0.8, from: 0 })
  gliders(b, [...left, ...right], 0.5)
  b.exits = right.filter(ws => ws.at.x > 15).slice(0, 3)
}

/** A few Worktrees feeding one large Workspace, with a swarm of agents working on it. */
function swarm(b: Builder) {
  const rng = b.rng
  const repo = repository(b, 2.8, 7)
  const ws = workspace(b, 13, 7, { size: 2.6, height: 1.4 })
  const n = between(rng, 2, 4)
  for (let k = 0; k < n; k++) {
    const wt = worktree(b, 7.6, 7 + (k - (n - 1) / 2) * 2.4)
    wire(b, repo, wt, 'link')
    wire(b, wt, ws, 'mount', { ...mountWire, slideB: (k - (n - 1) / 2) * 0.7 })
  }
  swarmOf(b, ws, between(rng, 8, 18))
  b.exits = [ws]
}

/** Several Worktrees from several Repositories mounted into one Workspace. */
function fanin(b: Builder) {
  const rng = b.rng
  const n = between(rng, 2, 3)
  const ws = workspace(b, 12.6, 7.6, { size: 2.2, height: 1.2 })
  for (let k = 0; k < n; k++) {
    const z = 7.6 + (k - (n - 1) / 2) * 4
    const repo = repository(b, 2.6, z, 0.7)
    const wt = worktree(b, 6.8, z, 0.85)
    wire(b, repo, wt, 'link')
    wire(b, wt, ws, 'mount', { ...mountWire, slideB: (k - (n - 1) / 2) * 0.8 })
  }
  const env = environment(b, 12.6, 2.4)
  wire(b, env, ws, 'env2', { thickness: 0.06, pulse: pulses.rail })
  const helpers = between(rng, 2, 3)
  for (let k = 0; k < helpers; k++) {
    const a = glider(b, [ws])
    // Spread the helpers around the big roof rather than on one corner.
    const angle = (k / helpers) * Math.PI * 1.2 + 0.2
    a.stations = [{ x: ws.at.x + Math.cos(angle) * 1.9, y: a.stations[0].y, z: ws.at.z + Math.sin(angle) * 1.9 }]
  }
  b.exits = [ws]
}

/** Repositories with two Worktrees each, and a farm of Devices next to their Workspaces. */
function multi(b: Builder) {
  const rng = b.rng
  const repos = between(rng, 2, 3)
  const wss: Entity[] = []
  for (let r = 0; r < repos; r++) {
    const rz = 2 + (r + 0.5) * (10.4 / repos)
    const repo = repository(b, 2.4, rz, 0.65)
    for (const dz of [-1.05, 1.05]) {
      const ws = addLane(b, repo, { x: 6.4, z: rz + dz }, { x: 10.6, z: rz + dz }, { scale: 0.75, link: 0.05, mount: 0.06, size: 0.85, height: 0.8 })
      wss.push(ws)
      if (rng() < 0.7)
        glider(b, [ws])
    }
  }
  const devices = between(rng, 2, 4)
  const wired = new Set<number>()
  for (let k = 0; k < devices; k++) {
    const index = Math.floor(((k + 0.5) / devices) * wss.length)
    wired.add(index)
    const d = device(b, 15.2, wss[index].at.z)
    wire(b, wss[index], d, 'cable', { thickness: 0.05, pulse: pulses.frames })
  }
  // Routes leave from Workspaces with no Device in the way.
  b.exits = wss.filter((_, k) => !wired.has(k)).slice(0, 4)
}

/** Flow top to bottom: two Repositories, a row of Worktrees each, a Workspace under each. */
function columns(b: Builder) {
  const rng = b.rng
  const wss: Entity[] = []
  for (const x0 of [1, 10.2]) {
    const n = between(rng, 2, 3)
    const repo = repository(b, x0 + 3.6, 2, 0.75)
    for (let k = 0; k < n; k++) {
      const x = x0 + 1 + k * (6.2 / (n - 1))
      const ws = addLane(b, repo, { x, z: 6.2 }, { x, z: 10.6 }, { scale: 0.8, link: 0.05, size: 1.1, height: 0.85 })
      wss.push(ws)
      if (rng() < 0.7)
        glider(b, [ws])
    }
  }
  b.exits = wss.filter(ws => ws.at.x > 10)
}

/** One Repository, a Worktree per job, and a column of gVisor Workspaces with a GPU each. */
function gpu(b: Builder) {
  const n = between(b.rng, 3, 4)
  const repo = repository(b, 2.6, 7.4)
  const wss: Entity[] = []
  for (let k = 0; k < n; k++) {
    const z = 2.2 + (k + 0.5) * (10.6 / n)
    const ws = addLane(b, repo, { x: 7, z }, { x: 11.6, z }, { scale: 0.75, runtime: 'gvisor', feature: 'gpu', size: 1.3 })
    wss.push(ws)
    glider(b, [ws])
  }
  b.exits = wss
}

/** Docker builders: Kata Workspaces, each with Docker inside its microVM. */
function builders(b: Builder) {
  pipeline(b, { runtime: 'kata', feature: 'docker', lanes: [2, 4] })
}

/** A device lab: one Workspace driving an arc of Devices. */
function lab(b: Builder) {
  const rng = b.rng
  const repo = repository(b, 2.6, 7)
  const ws = addLane(b, repo, { x: 6.8, z: 7 }, { x: 11, z: 7 }, { size: 1.6, height: 1.1 })
  const n = between(rng, 4, 6)
  const half = Math.ceil(n / 2)
  for (let k = 0; k < n; k++) {
    const side = k < half ? -1 : 1
    const m = k < half ? k : k - half
    const count = k < half ? half : n - half
    const a = side * (0.45 + (count === 1 ? 0.4 : (m / (count - 1)) * 0.8))
    const d = device(b, 11 + Math.cos(a) * 4, 7 + Math.sin(a) * 4.4)
    wire(b, ws, d, 'cable', { thickness: 0.05, pulse: pulses.frames })
  }
  glider(b, [ws], 'tester')
  b.exits = [ws]
}

/** A warm pool: rows of ready Workspaces on a tray; the ones an agent has claimed take their runtime colour. */
function warmpool(b: Builder) {
  const rng = b.rng
  const cols = between(rng, 4, 5)
  put(b, 'pool', 3 + (cols - 1) * 1.3, 7, poolBlock((cols - 1) * 2.6 + 2))
  const wss: Entity[] = []
  const claimed: Entity[] = []
  for (const z of [4.8, 9.2]) {
    for (let c = 0; c < cols; c++) {
      const take = rng() < 0.3 && claimed.length < 4
      const ws = workspace(b, 3 + c * 2.6, z, { size: 1, height: 0.7, runtime: take ? pick(rng, runtimeIds) : 'idle' })
      wss.push(ws)
      if (take)
        claimed.push(ws)
    }
  }
  for (const ws of claimed)
    glider(b, [ws])
  // Claimed Workspaces route out; ready ones wait on the tray, which routes out once.
  b.exits = claimed.length ? claimed.slice(0, 4) : [wss.at(-1)!]
}

/** A sandbox fleet: rows of small Workspaces chained to the dock, an agent in most. */
function fleet(b: Builder) {
  const rng = b.rng
  const cols = between(rng, 3, 4)
  b.exits = []
  for (let r = 0; r < 3; r++) {
    let prev: Entity | null = null
    for (let c = 0; c < cols; c++) {
      const ws = workspace(b, 3 + c * (14 / cols), 2.8 + r * 4.2, { size: 0.8, height: 0.6, runtime: pick(rng, ['gvisor', 'kata', 'runc'] as const) })
      if (prev)
        wire(b, prev, ws, 'route', { thickness: 0.05, pulse: pulses.route })
      prev = ws
      if (rng() < 0.8)
        glider(b, [ws])
    }
    b.exits.push(prev!)
  }
}

/** Many small Worktrees from one Repository, one per evaluation task, each with a small Workspace. */
function sweep(b: Builder) {
  const rng = b.rng
  const n = between(rng, 6, 8)
  const repo = repository(b, 2.4, 7)
  const wss: Entity[] = []
  for (let k = 0; k < n; k++) {
    const z = 1.6 + (k + 0.5) * (10.8 / n)
    const ws = addLane(b, repo, { x: 6.6, z }, { x: 10, z }, { scale: 0.6, link: 0.04, mount: 0.05, size: 0.75, height: 0.6, runtime: 'gvisor' })
    wss.push(ws)
    if (k % 2 === 0 && rng() < 0.9)
      glider(b, [ws])
  }
  b.exits = wss.filter((_, k) => k % 2 === 1).slice(0, 4)
}

/** A staircase of lanes, each with its own fork, mostly Windows desktops. */
function staircase(b: Builder) {
  const rng = b.rng
  const n = between(rng, 3, 4)
  const wss: Entity[] = []
  for (let k = 0; k < n; k++) {
    const z = 2.4 + k * (9.6 / (n - 1))
    const dx = k * 1.4
    const repo = repository(b, 1.8 + dx, z, 0.5)
    const runtime = rng() < 0.75 ? 'windows' : pick(rng, runtimeIds)
    const ws = addLane(b, repo, { x: 5 + dx, z }, { x: 9.4 + dx, z }, { scale: 0.8, link: 0.05, size: 1.2, runtime })
    wss.push(ws)
    if (rng() < 0.7)
      glider(b, [ws])
  }
  b.exits = wss
}

/** A platform team: one Workspace per feature, on the runtime each feature fits. */
function platform(b: Builder) {
  const repo = repository(b, 2.6, 7)
  const kinds: [RuntimeId, FeatureId][] = [
    ['runc', 'lxcfs'],
    ['gvisor', 'gpu'],
    ['kata', 'docker'],
  ]
  const wss = kinds.map(([runtime, feature], k) => {
    const z = 2.8 + k * 4.1
    return addLane(b, repo, { x: 7, z }, { x: 12, z }, { scale: 0.8, runtime, feature, size: 1.3 })
  })
  glider(b, [wss[0], wss[1]])
  glider(b, [wss[2]])
  if (b.rng() < 0.5)
    glider(b, [wss[1], wss[2]])
  b.exits = wss
}

const builderOf: Record<Layout, (b: Builder) => void> = {
  pipeline: b => pipeline(b),
  ring,
  swarm,
  multi,
  columns,
  fanin,
  gpu,
  lab,
  warmpool,
  fleet,
  builders,
  twin,
  sweep,
  staircase,
  platform,
  crescent,
}

/* Field plots: planning one plot. */

/** Where a namespace's routes leave it: a dock on its edge, or the cluster's own gateway when the cluster is just this plot. */
export type Ingress = 'dock' | 'gateway'

const ingressAt = { x: 21.05, z: 7 }
const smallGateway = 0.85
const ownGatewayX = ingressAt.x - 0.35

/** The setup of the plot at (i, j): its layout and every count come from a hash of the position. */
export function planPlot(i: number, j: number, ingress: Ingress = 'dock'): Plot {
  const rng = seeded(i, j)
  const layout = pick(rng, layouts)
  return buildPlot(layout, rng, ingress)
}

/** A plot of one layout, for tests and for laying out a chosen layout. */
export function buildPlot(layout: Layout, rng: Random, ingress: Ingress = 'dock'): Plot {
  const b: Builder = {
    rng,
    entities: [],
    crowd: [],
    exits: [],
    sizes: new Map(),
    stats: { repositories: 0, worktrees: 0, workspaces: 0, agents: 0 },
  }
  builderOf[layout](b)
  const exit = ingress === 'gateway'
    ? put(b, 'gateway', ownGatewayX, ingressAt.z, gatewayBlock(smallGateway, 1.4))
    : put(b, 'dock', ingressAt.x, ingressAt.z, dockBlock())
  const exits = b.exits.slice(0, 4)
  exits.forEach((ws, k) => {
    wire(b, ws, exit, 'route', { slideB: (k - (exits.length - 1) / 2) * 0.4, thickness: 0.05, pulse: pulses.route })
  })
  return { entities: b.entities, crowd: b.crowd, layout, stats: b.stats }
}

/** A plot mirrored left to right, so its dock faces the plot beside it. */
export function mirrorPlot(plot: Plot): Plot {
  const flip = (v: Vec3): Vec3 => ({ ...v, x: plotSize.x - v.x })
  return {
    ...plot,
    entities: plot.entities.map((e) => {
      const moved = moveEntity(e, flip)
      return e.kind === 'link' ? moved : { ...moved, parts: moved.parts.map(part => ({ ...part, x: -part.x })) }
    }),
    crowd: plot.crowd.map(a => ({ ...a, stations: a.stations.map(flip), targets: a.targets.map(flip) })),
  }
}

/* Clusters: neighbouring namespaces on one floor, sharing a gateway, bridged to other clusters. */

/** Columns and rows of plots on each side of the central one. */
export const fieldReach = { i: 3, j: 3 }

export interface Cluster {
  id: number
  i: number
  j: number
  w: number
  h: number
  /** The top of the gateway's hub, in world coordinates, where bridges leave it. */
  gateway: Vec3
}

const key = (i: number, j: number) => `${i},${j}`

/** The plot positions a block of `w` by `h` plots covers from (i, j). */
function cellsOf(c: { i: number, j: number, w: number, h: number }): [number, number][] {
  const cells: [number, number][] = []
  for (let di = 0; di < c.w; di++) {
    for (let dj = 0; dj < c.h; dj++)
      cells.push([c.i + di, c.j + dj])
  }
  return cells
}

const isSolo = (c: { w: number, h: number }) => c.w === 1 && c.h === 1

/** Splits the field into clusters of one, two, or four plots; the central plot is a cluster of its own. */
export function planClusters(): Cluster[] {
  const taken = new Set<string>([key(0, 0)])
  const clusters: Cluster[] = [{ id: 0, i: 0, j: 0, w: 1, h: 1, gateway: { x: central.gateway.x, y: gatewayCap(), z: central.gateway.z } }]
  const shapes: [number, number][] = [
    [2, 2],
    [2, 1],
    [1, 2],
    [1, 1],
  ]
  for (let j = -fieldReach.j; j <= fieldReach.j; j++) {
    for (let i = -fieldReach.i; i <= fieldReach.i; i++) {
      if (taken.has(key(i, j)))
        continue
      const roll = seeded(i * 7 + 31, j * 13 - 17)()
      const preferred = roll < 0.22 ? 0 : roll < 0.5 ? 1 : roll < 0.72 ? 2 : 3
      const fits = ([w, h]: [number, number]) =>
        cellsOf({ i, j, w, h }).every(([ci, cj]) => ci <= fieldReach.i && cj <= fieldReach.j && !taken.has(key(ci, cj)))
      const [w, h] = shapes.slice(preferred).find(fits) ?? [1, 1]
      for (const [ci, cj] of cellsOf({ i, j, w, h }))
        taken.add(key(ci, cj))
      const one = isSolo({ w, h })
      // Two wide: in the gap between its columns. One wide: at the dock edge of its plots.
      const gx = w === 2
        ? i * plotSpan.x + plotSize.x + (plotSpan.x - plotSize.x) / 2
        : i * plotSpan.x + (one ? ownGatewayX : ingressAt.x - 0.45)
      const gz = h === 2 ? j * plotSpan.z + plotSize.z + (plotSpan.z - plotSize.z) / 2 : j * plotSpan.z + ingressAt.z
      clusters.push({ id: clusters.length, i, j, w, h, gateway: { x: gx, y: gatewayCap(one ? smallGateway : 1), z: gz } })
    }
  }
  return clusters
}

export interface Plate {
  x: number
  z: number
  w: number
  d: number
}

/** The floor plates: one per cluster, covering its plots and the gaps between them. */
export function planFloor(clusters = planClusters()): Plate[] {
  return clusters.map(c => ({
    x: c.i * plotSpan.x,
    z: c.j * plotSpan.z,
    w: (c.w - 1) * plotSpan.x + plotSize.x,
    d: (c.h - 1) * plotSpan.z + plotSize.z,
  }))
}

/* The field: every plot around the central one, with shared gateways and bridges. */

export interface FieldPlot {
  i: number
  j: number
  origin: { x: number, z: number }
  plot: Plot
  cluster: number
  /** Build order, nearest the central plot first. */
  order: number
}

/** Id of an entity of a field plot, unique across the field. */
export const fieldId = (q: { i: number, j: number }, id: string) => `${q.i},${q.j}/${id}`

/** An entity in world coordinates, moved into the plot whose corner is at `origin`. */
function localize(e: Entity, origin: { x: number, z: number }): Entity {
  return moveEntity(e, v => ({ x: v.x - origin.x, y: v.y, z: v.z - origin.z }))
}

/** Every plot but the central one, nearest first, numbered in that order. */
function planFieldPlots(clusters: Cluster[]): FieldPlot[] {
  const clusterOf = new Map<string, Cluster>()
  for (const c of clusters) {
    for (const [i, j] of cellsOf(c))
      clusterOf.set(key(i, j), c)
  }

  const plots: FieldPlot[] = []
  for (let i = -fieldReach.i; i <= fieldReach.i; i++) {
    for (let j = -fieldReach.j; j <= fieldReach.j; j++) {
      if (i === 0 && j === 0)
        continue
      const c = clusterOf.get(key(i, j))!
      let plot = planPlot(i, j, isSolo(c) ? 'gateway' : 'dock')
      // The right-hand plots of a cluster two wide face left, toward the shared gateway.
      if (c.w === 2 && i === c.i + 1)
        plot = mirrorPlot(plot)
      plots.push({ i, j, origin: { x: i * plotSpan.x, z: j * plotSpan.z }, plot, cluster: c.id, order: 0 })
    }
  }
  const distance = (q: { i: number, j: number }) => Math.hypot(q.i * plotSpan.x, q.j * plotSpan.z) + seeded(q.i, q.j)() * 8
  plots.sort((a, b) => distance(a) - distance(b))
  plots.forEach((q, order) => {
    q.order = order
  })
  return plots
}

/**
 * Adds the shared gateway of each cluster of several plots, and the lines from its docks, to
 * the host plot of the cluster. Returns the field id of every cluster's gateway.
 */
function addClusterGateways(clusters: Cluster[], plots: FieldPlot[], hostOf: Map<number, FieldPlot>): Map<number, string> {
  const gatewayIds = new Map<number, string>([[0, 'gateway']])
  for (const c of clusters) {
    if (c.id === 0)
      continue
    const host = hostOf.get(c.id)!
    if (isSolo(c)) {
      gatewayIds.set(c.id, fieldId(host, host.plot.entities.find(e => e.kind === 'gateway')!.id))
      continue
    }
    const id = `cluster-${c.id}`
    gatewayIds.set(c.id, fieldId(host, id))
    const gate = fieldEntity(id, 'gateway', { x: c.gateway.x, y: 0, z: c.gateway.z }, gatewayBlock(), host.plot.entities.length)
    const extras: Entity[] = [gate]
    plots.filter(q => q.cluster === c.id).forEach((q, n) => {
      const dock = q.plot.entities.find(e => e.kind === 'dock')!
      const world = { ...dock, at: { x: dock.at.x + q.origin.x, y: 0, z: dock.at.z + q.origin.z } }
      extras.push(linkEntity(`dockline-${n}`, wireCurve(world, gate), 'route', [fieldId(q, dock.id), fieldId(host, id)], { order: host.plot.entities.length + 1 + n, thickness: 0.07, pulse: pulses.route }))
    })
    host.plot.entities.push(...extras.map(e => localize(e, host.origin)))
  }
  return gatewayIds
}

/** Pairs of gateways to bridge: a spanning tree from the central one, nearest first, plus a few loops. */
function planBridges(nodes: Vec3[]): [number, number][] {
  const inTree = new Set<number>([0])
  const edges: [number, number][] = []
  while (inTree.size < nodes.length) {
    let best: [number, number, number] | null = null
    for (const a of inTree) {
      for (let b = 0; b < nodes.length; b++) {
        if (inTree.has(b))
          continue
        const d = Math.hypot(nodes[a].x - nodes[b].x, nodes[a].z - nodes[b].z)
        if (!best || d < best[2])
          best = [a, b, d]
      }
    }
    edges.push([best![0], best![1]])
    inTree.add(best![1])
  }
  const loops = seeded(5, 5)
  for (let a = 0; a < nodes.length; a++) {
    const near = nodes
      .map((n, b) => ({ b, d: Math.hypot(n.x - nodes[a].x, n.z - nodes[a].z) }))
      .filter(({ b }) => b !== a && !edges.some(([x, y]) => (x === a && y === b) || (x === b && y === a)))
      .sort((x, y) => x.d - y.d)[0]
    if (near && near.d < 40 && loops() < 0.3)
      edges.push([a, near.b])
  }
  return edges
}

/** A bridge from gateway hub `a` to hub `b`: an arc over the floor, higher the longer it is. */
function bridgeCurve(a: Vec3, b: Vec3): Bezier {
  const L = Math.hypot(b.x - a.x, b.z - a.z)
  const lift = 1.6 + L * 0.09
  const dir = { x: (b.x - a.x) / L, z: (b.z - a.z) / L }
  return [
    a,
    { x: a.x + dir.x * L * 0.18, y: a.y + lift, z: a.z + dir.z * L * 0.18 },
    { x: b.x - dir.x * L * 0.18, y: b.y + lift, z: b.z - dir.z * L * 0.18 },
    b,
  ]
}

/** Every plot around the central one, nearest first, with its cluster's gateway and bridges. */
export function planField(): FieldPlot[] {
  const clusters = planClusters()
  const plots = planFieldPlots(clusters)

  // A shared gateway, its dock lines, and its bridges belong to the last plot of its cluster to build.
  const hostOf = new Map<number, FieldPlot>()
  for (const q of plots)
    hostOf.set(q.cluster, q)
  const gatewayIds = addClusterGateways(clusters, plots, hostOf)

  const nodes = clusters.map(c => c.gateway)
  planBridges(nodes).forEach(([a, b], n) => {
    // A bridge belongs to whichever field end builds last; the central plot never hosts one.
    const host = [a, b].filter(c => c !== 0).map(c => hostOf.get(c)!).sort((x, y) => y.order - x.order)[0]
    const bridge = linkEntity(`bridge-${n}`, bridgeCurve(nodes[a], nodes[b]), 'bridge', [gatewayIds.get(a)!, gatewayIds.get(b)!], { order: host.plot.entities.length + 20, thickness: 0.08, pulse: pulses.bridge })
    host.plot.entities.push(localize(bridge, host.origin))
  })
  return plots
}

/* The floor, the camera, and the chapters. */

/** The floor of a plate: a slab and a checker of tiles. */
export function floorParts(w = plotSize.x, d = plotSize.z): Part[] {
  const parts: Part[] = [box(w / 2, -0.1, d / 2, w, 0.2, d, 'floor')]
  for (let x = 0; x < w; x++) {
    for (let z = 0; z < d; z++) {
      if ((x + z) % 2 === 0)
        parts.push(box(x + 0.5, 0.002, z + 0.5, 1, 0.004, 1, 'tile'))
    }
  }
  return parts
}

export interface CameraFrame {
  target: Vec3
  /** Half of the visible height, in tiles, at a 16:10 viewport. */
  halfHeight: number
}

/** Where the camera looks in each chapter, in central plot coordinates. */
export const cameraFrames: Record<ChapterId, CameraFrame> = {
  hero: { target: { x: 12.4, y: 0.8, z: 7 }, halfHeight: 4.8 },
  repository: { target: { x: 3.4, y: 0.8, z: 7.35 }, halfHeight: 3.6 },
  worktree: { target: { x: 5.6, y: 0.6, z: 7.35 }, halfHeight: 5.8 },
  environment: { target: { x: 11, y: 0.6, z: 3 }, halfHeight: 4.4 },
  workspace: { target: { x: 10.4, y: 0.8, z: 7.3 }, halfHeight: 6.2 },
  agent: { target: { x: 11.4, y: 1.3, z: 7.3 }, halfHeight: 5.4 },
  device: { target: { x: 14, y: 0.8, z: 11 }, halfHeight: 4 },
  features: { target: { x: 12.2, y: 0.7, z: 7 }, halfHeight: 4.6 },
  gateway: { target: { x: 17.4, y: 0.6, z: 7.3 }, halfHeight: 6.8 },
  field: { target: { x: 11, y: 0, z: 7 }, halfHeight: 38 },
}

export function chapterIndex(id: ChapterId): number {
  return chapters.indexOf(id)
}

/** The chapter nearest a scroll progress in [0, 1]. */
export function chapterAt(progress: number): ChapterId {
  const q = Math.min(1, Math.max(0, progress))
  return chapters[Math.round(q * (chapters.length - 1))]
}

/**
 * Whether a block of the central plot stands in a chapter. The hero shows the finished
 * setup; the story then takes it apart and builds it again, one chapter at a time.
 */
export function isPlaced(entity: { chapter: ChapterId, until?: ChapterId }, chapter: ChapterId): boolean {
  if (chapter === 'hero')
    return entity.chapter !== 'field'
  const c = chapterIndex(chapter)
  return chapterIndex(entity.chapter) <= c && (!entity.until || c <= chapterIndex(entity.until))
}

/** The kinds of block a chapter of the central plot adds, for its legend. */
export function kindsOf(chapter: ChapterId): EntityKind[] {
  const kinds = planCentral().filter(e => e.chapter === chapter && e.kind !== 'link' && e.kind !== 'layers').map(e => e.kind)
  return [...new Set(kinds)]
}

/** Totals of several plots. */
export function sumStats(stats: FloorStats[]): FloorStats {
  return stats.reduce((a, s) => ({
    repositories: a.repositories + s.repositories,
    worktrees: a.worktrees + s.worktrees,
    workspaces: a.workspaces + s.workspaces,
    agents: a.agents + s.agents,
  }), { repositories: 0, worktrees: 0, workspaces: 0, agents: 0 })
}
