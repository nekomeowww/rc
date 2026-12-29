import type { ColorRange, Detail, Piece } from './geometry'
import type { AgentId, ChapterId, Entity, EntityKind, FieldPlot, FloorStats, Paint } from './layout'
import type { GlidePose, Vec3 } from './motion'

import * as THREE from 'three'

import { coarse, edgesGeometry, fine, piecesGeometry, withEndCaps } from './geometry'
import {
  agentParts,
  agents,
  cameraFrames,
  central,
  centralLanes,
  chapterAt,
  chapterIndex,
  commitBands,
  floorParts,
  isPlaced,
  planCentral,
  planField,
  planFloor,
  runtimes,
  stationOf,
  sumStats,
  visitorStationOf,
} from './layout'
import { osMarks } from './marks'
import { buildSeconds, commitsAt, easeOutBack, ghostLead, glidePose, lastCommitAt, partSeconds, partStart, swarmPose } from './motion'
import { applyGhostShader, applyGrowShader } from './shaders'
import { iconTexture, softShadowTexture, stencilTexture, svgIconUrl, toonGradient } from './textures'

/* Theme. */

interface Theme {
  base: Record<Exclude<Paint, `runtime:${string}` | `agent:${string}`>, string>
  /** Colour of the light that travels inside each kind of connection. */
  glow: Partial<Record<Paint, string>>
  /** Lightness of the floor plate's left and right faces, relative to its top. */
  sides: [number, number]
  shadow: number
  ghost: string
  ghostFill: number
  /** Ink and strength of the operating system marks painted on the floor. */
  mark: string
  markOpacity: number
}

/*
 * Neutral greys carry the storage, violet carries rc itself (the Environment layers, the
 * gateway, the blueprints of what is about to be built), and two bright families carry what
 * differs from block to block: the runtime of a Workspace and the agent working through it.
 */
const themes: Record<'light' | 'dark', Theme> = {
  light: {
    base: {
      floor: '#f4f4f6',
      tile: '#ececf0',
      graphite: '#4a4a53',
      ring: '#7a7a85',
      mirror: '#f4f4f5',
      concrete: '#e4e4e9',
      idle: '#d4d4d8',
      link: '#cfcfd7',
      mount: '#c4b5fd',
      route: '#a5b4fc',
      cable: '#52525b',
      bridge: '#c4b5fd',
      env0: '#ede9fe',
      env1: '#c4b5fd',
      env2: '#a78bfa',
      env3: '#7c3aed',
      dark: '#27272a',
      screen: '#38bdf8',
      container: '#94a3b8',
      flame: '#fb923c',
      gauge: '#4ade80',
      gate: '#7c3aed',
    },
    glow: {
      mount: '#7c3aed',
      route: '#6366f1',
      env2: '#7c3aed',
      cable: '#0ea5e9',
      bridge: '#7c3aed',
    },
    sides: [0.9, 0.8],
    shadow: 0.16,
    ghost: '#7c3aed',
    ghostFill: 0.14,
    mark: '#18181b',
    markOpacity: 0.18,
  },
  dark: {
    base: {
      floor: '#1f1f24',
      tile: '#1b1b20',
      graphite: '#44444e',
      ring: '#62626d',
      mirror: '#d4d4d8',
      concrete: '#30303a',
      idle: '#3f3f46',
      link: '#3c3c46',
      mount: '#6d28d9',
      route: '#4f46e5',
      cable: '#71717a',
      bridge: '#5b21b6',
      env0: '#ede9fe',
      env1: '#c4b5fd',
      env2: '#a78bfa',
      env3: '#7c3aed',
      dark: '#18181b',
      screen: '#38bdf8',
      container: '#64748b',
      flame: '#fb923c',
      gauge: '#4ade80',
      gate: '#8b5cf6',
    },
    glow: {
      mount: '#a78bfa',
      route: '#818cf8',
      env2: '#c4b5fd',
      cable: '#38bdf8',
      bridge: '#a78bfa',
    },
    sides: [0.82, 0.68],
    shadow: 0.4,
    ghost: '#a78bfa',
    ghostFill: 0.18,
    mark: '#ffffff',
    markOpacity: 0.14,
  },
}

function paintColor(theme: Theme, paint: Paint): string {
  if (paint.startsWith('runtime:'))
    return runtimes[paint.slice('runtime:'.length) as keyof typeof runtimes].color
  if (paint.startsWith('agent:'))
    return agents[paint.slice('agent:'.length) as AgentId].color
  return theme.base[paint as keyof Theme['base']]
}

/*
 * Runtime logos ship with the docs (`content/public/logos/runtimes/SOURCES.md`); Windows uses
 * the MingCute mark from `marks.ts`.
 */
const runtimeLogos: Record<keyof typeof runtimes, string> = {
  runc: `${import.meta.env.BASE_URL}logos/runtimes/runc.svg`,
  gvisor: `${import.meta.env.BASE_URL}logos/runtimes/gvisor.png`,
  kata: `${import.meta.env.BASE_URL}logos/runtimes/kata-containers.png`,
  windows: svgIconUrl(osMarks.windows, '#000'),
}

/* Pieces and timing. */

const origin: Vec3 = { x: 0, y: 0, z: 0 }

/** A stable phase in [0, 1) for a name, so connections do not pulse in step. */
function phaseOf(name: string): number {
  let h = 2166136261
  for (let i = 0; i < name.length; i++)
    h = Math.imul(h ^ name.charCodeAt(i), 16777619)
  return ((h >>> 0) % 1000) / 1000
}

function pulseOf(entity: Entity): [number, number, number] {
  const p = entity.pulse
  return p ? [p.rate, p.count, p.phase ?? phaseOf(entity.id)] : [0, 0, 0]
}

/**
 * The parts of an entity that show at `detail`, as pieces placed at `offset` whose ghost appears
 * at build time `begin` and whose parts grow one after another from then.
 */
function entityPieces(entity: Entity, detail: Detail, offset = origin, begin = 0): Piece[] {
  const parts = entity.parts.filter(p => p.shape === 'tube' || Math.min(p.w, p.h, p.d) >= detail.minSize)
  const done = begin + buildSeconds(parts.length)
  const pulse = pulseOf(entity)
  return parts.map((part, i) => ({ part, offset, start: begin + partStart(i, parts.length), ghost: begin, done, pulse }))
}

/** Moves `value` toward `target` at `rate` per second, so a switch reads as a short ease. */
function approach(value: number, target: number, dt: number, rate: number): number {
  return value < target ? Math.min(target, value + dt * rate) : Math.max(target, value - dt * rate)
}

function clamp01(value: number): number {
  return Math.min(1, Math.max(0, value))
}

/** Eases `value`, clamped to [0, 1], in and out (a cubic smoothstep). */
function smooth01(value: number): number {
  const u = clamp01(value)
  return u * u * (3 - 2 * u)
}

/** Seconds a commit takes to travel down a mount line to its Worktree. */
const shotSeconds = 0.9

/** Seconds after a connection starts that the block it leads to starts: when its line is nearly there. */
const leadSeconds = ghostLead + partSeconds * 0.55

/** How far blocks out of focus fade toward the floor while a lane is hovered or a kind is highlighted. */
const outOfFocusFade = 0.74

/* Camera. */

/** Camera direction: the classic 2:1 isometric view. */
const viewDirection = new THREE.Vector3(1, 0.8165, 1).normalize()
const up = new THREE.Vector3(0, 1, 0)

/* Floating labels. */

function createTag(layer: HTMLElement, text: string): HTMLElement {
  const el = document.createElement('span')
  el.style.cssText = [
    'position:absolute',
    'left:0',
    'top:0',
    'padding:1px 8px',
    'border-radius:999px',
    'font-size:12px',
    'line-height:1.5',
    'font-weight:500',
    'white-space:nowrap',
    'background:hsl(var(--background)/0.86)',
    'color:hsl(var(--foreground)/0.8)',
    'backdrop-filter:blur(4px)',
    'transition:opacity .3s ease',
    'opacity:0',
  ].join(';')
  el.textContent = text
  layer.append(el)
  return el
}

/** Writes a label style only when it changes, so a still frame does not dirty the page's style. */
const writtenStyles = new WeakMap<HTMLElement, Record<string, string>>()
function setStyle(el: HTMLElement, name: 'opacity' | 'transform', value: string) {
  let last = writtenStyles.get(el)
  if (!last) {
    last = {}
    writtenStyles.set(el, last)
  }
  if (last[name] === value)
    return
  last[name] = value
  el.style[name] = value
}

/** A label's width, measured once it has laid out; labels never change text. */
const labelWidths = new WeakMap<HTMLElement, number>()
function labelWidth(el: HTMLElement): number {
  let w = labelWidths.get(el)
  if (!w) {
    w = el.offsetWidth
    if (w > 0)
      labelWidths.set(el, w)
  }
  return w || 80
}

/* Public API. */

export interface HoverInfo {
  kind: EntityKind
  label?: string
}

export interface FactoryOptions {
  dark: boolean
  /** Build without motion; agents and light stand still. */
  still: boolean
  /** Layer the scene writes its floating labels into. */
  labelLayer: HTMLElement
  /** How far the focus moves right and up, as fractions of the viewport, to leave room for text. */
  focusShift: () => { x: number, y: number }
  onStats?: (stats: FloorStats) => void
  onHover?: (info: HoverInfo | null, x: number, y: number) => void
}

export interface Factory {
  setProgress: (progress: number) => void
  setDark: (dark: boolean) => void
  /** Brings blocks of these kinds forward and fades the rest, or clears it with null. */
  highlight: (kinds: EntityKind[] | null) => void
  resize: () => void
  start: () => void
  stop: () => void
  dispose: () => void
}

/* Scene state. */

type BuildState = 'hidden' | 'building' | 'built' | 'removing'

/** Something that is built on the floor: one block of the central plot, or a whole field plot. */
interface Build {
  group: THREE.Group
  solid: THREE.Mesh
  ghost: THREE.Mesh
  edges: THREE.LineSegments | null
  /** Build time, shared by the solid, ghost, and edge shaders. */
  time: THREE.IUniform<number>
  fade: THREE.IUniform<number>
  shot: THREE.IUniform<THREE.Vector3>
  shotColor: THREE.IUniform<THREE.Color>
  /** Build time at which everything is done and the ghost is gone, and when its last part is grown. */
  total: number
  grown: number
  ranges: ColorRange[]
  state: BuildState
  /** Build time when the current move started, the clock time it started at, and its speed. */
  from: number
  since: number
  speed: number
}

/** A block of the central plot. */
interface Block {
  entity: Entity
  build: Build
  shadow: THREE.Mesh | null
  ripple: THREE.Mesh | null
  /** Clock time the last ripple started, and the build time of the previous frame. */
  rippleAt: number
  lastTime: number
  tag?: HTMLElement
}

/** An agent of the central plot, hovering beside the Workspaces it works through. */
interface LaneAgent {
  block: Block
  worktree: Block
  mount: Block
  /** The agent's colour, for its commits. */
  tint: THREE.Color
  stations: Vec3[]
  targets: Vec3[]
  beam: THREE.Mesh
  beamMaterial: THREE.MeshBasicMaterial
  spotMaterial: THREE.MeshBasicMaterial
  spot: THREE.Mesh
  bands: THREE.Mesh[]
  bandMaterial: THREE.MeshToonMaterial
  /** How far each band is lit, from 0 to 1, eased toward the commit count. */
  bandLevels: number[]
  beamLevel: number
  pose: GlidePose
  /** Its pose at home, at its first station. */
  rest: GlidePose
  phase: number
}

interface FieldEntry {
  plot: FieldPlot
  build: Build | null
  want: boolean
  /** Clock time its build should start. */
  at: number
  /** Index of its first agent in the crowd. */
  crowd: number
}

type IdleCallback = (deadline: { timeRemaining: () => number }) => void

/** Draws the factory floor into a canvas. Returns null when WebGL is not available. */
export function createFactory(canvas: HTMLCanvasElement, options: FactoryOptions): Factory | null {
  /* Renderer, scene, and shared resources. */

  let renderer: THREE.WebGLRenderer
  try {
    renderer = new THREE.WebGLRenderer({ canvas, antialias: true, alpha: true })
  }
  catch {
    return null
  }
  // NOTICE: checking shader errors reads the program info log, which blocks on the compile.
  renderer.debug.checkShaderErrors = import.meta.env.DEV
  // NOTICE: the canvas fills the viewport, so on a 4K or high-DPI screen a full pixel ratio
  // means 8 to 16 million fragments a frame. Cap the drawn pixels near 1440p instead.
  const maxPixels = 2560 * 1440
  function fitPixelRatio(width: number, height: number) {
    renderer.setPixelRatio(Math.min(window.devicePixelRatio, 2, Math.max(1, Math.sqrt(maxPixels / Math.max(1, width * height)))))
  }

  const scene = new THREE.Scene()
  const camera = new THREE.OrthographicCamera(-1, 1, 1, -1, 0.1, 1000)
  // NOTICE: three.js lights carry physical units; a light of intensity π lights a white
  // surface to full white, so these two add up to just over full on the top face.
  scene.add(new THREE.AmbientLight(0xFFFFFF, Math.PI * 0.5))
  const sun = new THREE.DirectionalLight(0xFFFFFF, Math.PI * 0.5)
  sun.position.set(0.3, 1, 0.6)
  scene.add(sun)

  const gradientMap = toonGradient()
  const shadowTexture = softShadowTexture()
  const shadowGeometry = new THREE.PlaneGeometry(1, 1).rotateX(-Math.PI / 2)
  const rippleGeometry = new THREE.RingGeometry(0.47, 0.5, 64).rotateX(-Math.PI / 2)
  const bandGeometry = new THREE.CylinderGeometry(0.64, 0.64, 0.075, 40)
  const beamGeometry = new THREE.CylinderGeometry(1, 1, 1, 10, 1, true).translate(0, 0.5, 0)
  const spotGeometry = new THREE.CircleGeometry(0.22, 32).rotateX(-Math.PI / 2)
  const screenGeometry = new THREE.BoxGeometry(0.02, 1.24, 0.66)
  // Disposed with the factory, on top of what the scene holds when it is taken down.
  const disposables: { dispose: () => void }[] = [
    gradientMap,
    shadowTexture,
    shadowGeometry,
    rippleGeometry,
    bandGeometry,
    beamGeometry,
    spotGeometry,
    screenGeometry,
  ]

  let theme = themes[options.dark ? 'dark' : 'light']
  let chapter: ChapterId = 'hero'
  let frame = 0
  let running = false
  let disposed = false
  let hovered: Block | null = null
  let highlighted: Set<EntityKind> | null = null
  const now = () => performance.now() / 1000

  /* Materials of a build. */

  const clock = { value: 0 }
  const fadeColor = { value: new THREE.Color(theme.base.floor) }
  const ghostMaterials = new Set<THREE.MeshBasicMaterial>()
  const edgeMaterials = new Set<THREE.LineBasicMaterial>()

  /** Makes a hidden build of pieces and adds it to the scene; `outline` draws the blueprint edges of its ghost. */
  function makeBuild(pieces: Piece[], detail: Detail, outline: boolean): Build {
    const time = { value: 0 }
    const fade = { value: 0 }
    // A shot long past: nothing has been sent along the build yet.
    const shot = { value: new THREE.Vector3(-100, 1, 1) }
    const shotColor = { value: new THREE.Color() }
    const { geometry, ranges } = piecesGeometry(pieces, detail)
    const solidMaterial = new THREE.MeshToonMaterial({ vertexColors: true, gradientMap })
    applyGrowShader(solidMaterial, { uTime: time, uClock: clock, uFade: fade, uFadeColor: fadeColor, uShot: shot, uShotColor: shotColor })
    const solid = new THREE.Mesh(geometry, solidMaterial)

    const ghostMaterial = new THREE.MeshBasicMaterial({
      color: theme.ghost,
      transparent: true,
      opacity: theme.ghostFill,
      depthWrite: false,
      polygonOffset: true,
      polygonOffsetFactor: 2,
      polygonOffsetUnits: 2,
    })
    applyGhostShader(ghostMaterial, 'rc-ghost', { uTime: time, uClock: clock })
    ghostMaterials.add(ghostMaterial)
    const ghost = new THREE.Mesh(geometry, ghostMaterial)
    ghost.renderOrder = 1

    let edges: THREE.LineSegments | null = null
    const lines = outline ? edgesGeometry(pieces) : null
    if (lines) {
      const edgeMaterial = new THREE.LineBasicMaterial({ color: theme.ghost, transparent: true, opacity: 0.7, depthWrite: false })
      applyGhostShader(edgeMaterial, 'rc-ghost-line', { uTime: time, uClock: clock })
      edgeMaterials.add(edgeMaterial)
      edges = new THREE.LineSegments(lines, edgeMaterial)
      edges.renderOrder = 2
    }

    const group = new THREE.Group()
    group.add(solid, ghost)
    if (edges)
      group.add(edges)
    group.visible = false
    const total = Math.max(...pieces.map(p => p.done)) + 0.35
    const grown = Math.max(...pieces.map(p => p.start)) + partSeconds
    const build: Build = { group, solid, ghost, edges, time, fade, shot, shotColor, total, grown, ranges, state: 'hidden', from: 0, since: 0, speed: 1 }
    paintBuild(build)
    scene.add(group)
    return build
  }

  /** Writes the theme's paint and glow colours into a build's vertices. */
  function paintBuild(build: Build) {
    const colors = build.solid.geometry.attributes.color as THREE.BufferAttribute
    const glows = build.solid.geometry.attributes.aGlowColor as THREE.BufferAttribute
    const c = new THREE.Color()
    const g = new THREE.Color()
    for (const range of build.ranges) {
      c.set(paintColor(theme, range.paint))
      g.set(theme.glow[range.paint] ?? '#ffffff')
      for (let i = range.start; i < range.start + range.count; i++) {
        colors.setXYZ(i, c.r, c.g, c.b)
        glows.setXYZ(i, g.r, g.g, g.b)
      }
    }
    colors.needsUpdate = true
    glows.needsUpdate = true
  }

  // Details that move on their own, outside the growth shader, share one material per paint.
  const plainMaterials = new Map<Paint, THREE.MeshToonMaterial>()
  function plain(paint: Paint): THREE.MeshToonMaterial {
    let m = plainMaterials.get(paint)
    if (!m) {
      m = new THREE.MeshToonMaterial({ color: paintColor(theme, paint), gradientMap })
      plainMaterials.set(paint, m)
    }
    return m
  }

  /* Building and taking apart. */

  function startBuild(build: Build, at: number) {
    build.from = build.state === 'hidden' ? 0 : build.time.value
    build.state = 'building'
    build.since = at
    build.speed = 1
  }

  function startRemove(build: Build, at: number, speed = 1.6) {
    build.from = build.time.value
    build.state = 'removing'
    build.since = at
    build.speed = speed
  }

  const isOn = (b: Build) => b.state === 'building' || b.state === 'built'
  /** Whether a build counts on the floor: built, or past the middle of its build. */
  const landed = (b: Build | null) => !!b && (b.state === 'built' || (b.state === 'building' && b.time.value > b.total * 0.5))

  /** Moves a build's time along its current move, and shows only what it has to draw. */
  function advance(build: Build, t: number) {
    const elapsed = Math.max(0, t - build.since) * build.speed
    if (build.state === 'building') {
      build.time.value = options.still ? build.total : Math.min(build.total, build.from + elapsed)
      if (build.time.value >= build.total)
        build.state = 'built'
    }
    else if (build.state === 'removing') {
      build.time.value = options.still ? 0 : Math.max(0, build.from - elapsed)
      if (build.time.value <= 0)
        build.state = 'hidden'
    }
    build.group.visible = build.state !== 'hidden' && build.time.value > 0
    // A finished build has no ghost left; skip drawing it instead of drawing it at zero alpha.
    const ghosting = build.state !== 'built'
    build.ghost.visible = ghosting
    if (build.edges)
      build.edges.visible = ghosting
  }

  /* The central plot: one build per block, so each can be built, hovered, and faded on its own. */

  const blocks: Block[] = planCentral().map((entity) => {
    const build = makeBuild(entityPieces(entity, fine), fine, entity.kind !== 'link')
    build.group.position.set(entity.at.x, entity.at.y, entity.at.z)
    let shadow: THREE.Mesh | null = null
    let ripple: THREE.Mesh | null = null
    if (entity.kind !== 'link' && entity.kind !== 'layers' && entity.kind !== 'feature') {
      shadow = new THREE.Mesh(shadowGeometry, new THREE.MeshBasicMaterial({ map: shadowTexture, color: 0x000000, transparent: true, opacity: 0, depthWrite: false }))
      // An agent hovers; its shadow stays on the floor.
      shadow.position.y = (entity.kind === 'agent' ? -entity.at.y : 0) + 0.012
      shadow.renderOrder = -1
      const spread = entity.kind === 'agent' ? 1.6 : 1.5
      shadow.scale.set(entity.footprint.w * spread, 1, (entity.footprint.round ? entity.footprint.w : entity.footprint.d) * spread)
      build.group.add(shadow)
      if (entity.kind !== 'agent') {
        ripple = new THREE.Mesh(rippleGeometry, new THREE.MeshBasicMaterial({ color: theme.ghost, transparent: true, opacity: 0, depthWrite: false }))
        ripple.position.y = 0.02
        build.group.add(ripple)
      }
    }
    return { entity, build, shadow, ripple, rippleAt: -10, lastTime: 0 }
  })
  const byId = new Map(blocks.map(b => [b.entity.id, b]))
  const blockOfMesh = new Map(blocks.map(b => [b.build.solid, b]))

  for (const block of blocks) {
    if (block.entity.label)
      block.tag = createTag(options.labelLayer, block.entity.label)
  }
  // A client's label and socket sit where its line starts on the floor.
  const clients = central.clients.map((client, n) => {
    const block = byId.get(`client-${n}`)!
    return { block, tag: createTag(options.labelLayer, client.label), start: block.entity.parts[0].curve![0] }
  })

  /** Fades a block toward the floor when it is out of focus, and runs its shadow and ripple. */
  function poseBlock(block: Block, t: number) {
    const { build, entity } = block
    advance(build, t)

    // Others fade toward the floor while a lane is hovered or a kind is highlighted.
    let fade = 0
    if (highlighted)
      fade = highlighted.has(entity.kind) ? 0 : outOfFocusFade
    else if (hovered && hovered.entity.lane !== null && entity.lane !== null && entity.lane !== hovered.entity.lane)
      fade = outOfFocusFade
    // Without motion a frame is drawn only on change, so the fade lands at once instead of easing.
    build.fade.value = options.still ? fade : build.fade.value + (fade - build.fade.value) * 0.18

    if (block.shadow) {
      const grown = clamp01((build.time.value - ghostLead) / partSeconds)
      ;(block.shadow.material as THREE.MeshBasicMaterial).opacity = theme.shadow * grown * (1 - build.fade.value * 0.8)
    }

    // A ripple runs out over the floor when the last part of a block lands.
    if (block.ripple) {
      if (block.lastTime < build.grown && build.time.value >= build.grown && build.state === 'building')
        block.rippleAt = t
      const u = (t - block.rippleAt) / 0.7
      const material = block.ripple.material as THREE.MeshBasicMaterial
      if (u >= 0 && u < 1 && !options.still) {
        const s = Math.max(entity.footprint.w, entity.footprint.d) * (1.05 + u * 0.7)
        block.ripple.scale.set(s, 1, s)
        material.opacity = 0.45 * (1 - u) ** 2
      }
      else {
        material.opacity = 0
      }
    }
    block.lastTime = build.time.value
  }

  /* Agents of the central plot and their commits. */

  const workspaceSize = central.workspaceSize
  const laneAgents: LaneAgent[] = []
  centralLanes.forEach((lane, k) => {
    const block = byId.get(`agent-${k}`)
    if (!lane.agent || !block)
      return
    const spots = lane.visits.map((v, n) => {
      const ws = byId.get(`workspace-${v}`)!.entity
      return n === 0 ? stationOf(ws, workspaceSize) : visitorStationOf(ws, workspaceSize)
    })
    const color = agents[lane.agent].color
    const beamMaterial = new THREE.MeshBasicMaterial({ color, transparent: true, opacity: 0, depthWrite: false })
    const beam = new THREE.Mesh(beamGeometry, beamMaterial)
    // The beam is placed by its matrix, from the agent to its target.
    beam.matrixAutoUpdate = false
    const spotMaterial = new THREE.MeshBasicMaterial({ color, transparent: true, opacity: 0, depthWrite: false })
    const spot = new THREE.Mesh(spotGeometry, spotMaterial)
    scene.add(beam, spot)
    const worktree = byId.get(`worktree-${k}`)!
    // Each lane's bands get their own material, so they fade with their Worktree.
    const bandMaterial = new THREE.MeshToonMaterial({ color, gradientMap })
    const bands = commitBands.map((y) => {
      const band = new THREE.Mesh(bandGeometry, bandMaterial)
      band.position.y = y
      band.visible = false
      worktree.build.group.add(band)
      return band
    })
    const stations = spots.map(s => s.station)
    const rest: GlidePose = { ...stations[0], station: 0, beam: 1, heading: origin, travel: 0 }
    laneAgents.push({
      block,
      worktree,
      mount: byId.get(`mount-${k}`)!,
      tint: new THREE.Color(color),
      stations,
      targets: spots.map(s => s.target),
      beam,
      beamMaterial,
      spot,
      spotMaterial,
      bands,
      bandMaterial,
      bandLevels: bands.map(() => 0),
      beamLevel: 0,
      pose: rest,
      rest,
      phase: k * 2.3,
    })
  })

  const beamDirection = new THREE.Vector3()
  const beamScale = new THREE.Vector3()
  const beamRotation = new THREE.Quaternion()

  /** Places a beam from `from` to `to`, `width` thick. */
  function aimBeam(matrix: THREE.Matrix4, from: THREE.Vector3, to: Vec3, width: number) {
    beamDirection.set(to.x - from.x, to.y - from.y, to.z - from.z)
    const length = beamDirection.length()
    beamRotation.setFromUnitVectors(up, beamDirection.normalize())
    matrix.compose(from, beamRotation, beamScale.set(width, length, width))
  }

  const beamFrom = new THREE.Vector3()
  function animateAgents(time: number, dt: number) {
    for (const la of laneAgents) {
      const { block, worktree, mount, beam, spot, bands } = la
      const working = block.build.state === 'built'
      const workStart = block.build.since + block.build.total
      const since = time - workStart
      // While an agent is taken apart it stays where it was, instead of jumping home first.
      if (working && !options.still)
        la.pose = glidePose(since, la.stations, la.phase)
      else if (block.build.state === 'hidden' || options.still)
        la.pose = la.rest
      const pose = la.pose
      // The beam eases on after the agent is built and off as soon as it leaves.
      la.beamLevel = options.still ? (working ? 1 : 0) : approach(la.beamLevel, working ? 1 : 0, dt, 2.5)
      block.build.group.position.set(pose.x, pose.y, pose.z)
      // Lean into a glide, and level out at the station.
      const lean = Math.sin(Math.PI * pose.travel) * 0.22
      block.build.group.rotation.set(pose.heading.z * lean, 0, -pose.heading.x * lean)
      if (block.shadow)
        block.shadow.position.y = -pose.y + 0.012

      // The beam runs from the agent down to the roof it works on.
      const target = la.targets[pose.station]
      const strength = pose.beam * la.beamLevel * (1 - block.build.fade.value)
      la.beamMaterial.opacity = 0.55 * strength
      beam.visible = strength > 0.01
      if (beam.visible)
        aimBeam(beam.matrix, beamFrom.set(pose.x, pose.y + 0.05, pose.z), target, 0.035)
      const flicker = 0.75 + 0.25 * Math.sin(time * 6 + la.phase)
      la.spotMaterial.opacity = 0.5 * strength * flicker
      spot.position.set(target.x, target.y + 0.004, target.z)
      spot.scale.setScalar(0.7 + 0.3 * flicker)

      // Commits: a shot of the agent's colour runs down the mount line, then a band lights on the Worktree.
      const live = working && worktree.build.state === 'built' && mount.build.state === 'built'
      const visits = la.stations.length
      const last = live && !options.still ? lastCommitAt(since, visits, la.phase) : null
      if (last !== null) {
        mount.build.shot.value.set(workStart + last, shotSeconds, -1)
        mount.build.shotColor.value.copy(la.tint)
      }
      const stack = live ? (options.still ? 2 : commitsAt(since - shotSeconds, visits, la.phase)) : 0
      // A band swells into place when its commit lands, and the full stack drains top first.
      bands.forEach((band, n) => {
        const want = n < stack ? 1 : 0
        const level = options.still ? want : approach(la.bandLevels[n], want, dt, want ? 5 : 3 + (bands.length - n))
        la.bandLevels[n] = level
        band.visible = level > 0.01
        const e = easeOutBack(level)
        band.scale.set(0.9 + 0.1 * e, Math.max(0.01, level), 0.9 + 0.1 * e)
      })
      la.bandMaterial.color.copy(la.tint).lerp(fadeColor.value, worktree.build.fade.value)
    }
  }

  /* Clients: a client's line starts at a socket on the floor, so it does not end bluntly on bare tiles. */

  const socketGeometry = new THREE.CylinderGeometry(0.26, 0.3, 0.1, 32).translate(0, 0.05, 0)
  const socketRimGeometry = new THREE.CylinderGeometry(0.13, 0.13, 0.12, 24).translate(0, 0.06, 0)
  disposables.push(socketGeometry, socketRimGeometry)
  const sockets = clients.map(({ block, start }) => {
    const group = new THREE.Group()
    group.add(new THREE.Mesh(socketGeometry, plain('concrete')), new THREE.Mesh(socketRimGeometry, plain('gate')))
    group.position.set(start.x - block.entity.at.x, 0, start.z - block.entity.at.z)
    group.scale.setScalar(0)
    block.build.group.add(group)
    return { block, group }
  })

  /** Sockets rise as their line starts to draw. */
  function animateSockets() {
    for (const { block, group } of sockets)
      group.scale.setScalar(smooth01(block.build.time.value / (ghostLead + 0.2)))
  }

  /*
   * Decals: each Workspace carries its runtime stencilled high on its right face, like the
   * markings on a shipping container, and the mark of its operating system is painted faintly
   * on the floor beside it.
   */

  const osTextures = { linux: iconTexture(osMarks.linux), windows: iconTexture(osMarks.windows) }
  const decalPlane = new THREE.PlaneGeometry(1, 1)
  disposables.push(osTextures.linux, osTextures.windows, decalPlane)
  const decals = centralLanes.map((lane, k) => {
    const block = byId.get(`workspace-${k}`)!
    const body = new THREE.Color(runtimes[lane.runtime].color)
    const light = body.r * 0.299 + body.g * 0.587 + body.b * 0.114 > 0.45
    const stencilMap = stencilTexture(runtimes[lane.runtime].label, light ? '#18181b' : '#fafafa', runtimeLogos[lane.runtime])
    disposables.push(stencilMap)
    const stencilMaterial = new THREE.MeshBasicMaterial({ map: stencilMap, transparent: true, opacity: 0, depthWrite: false })
    const stencil = new THREE.Mesh(decalPlane, stencilMaterial)
    stencil.scale.set(0.64, 0.2, 1)
    // In the top-left corner of the right (+x) face, as seen from the camera: +z is its left
    // edge. Kept inside the flat part of the face, clear of the rounded edges and the slot.
    stencil.rotation.y = Math.PI / 2
    stencil.position.set(workspaceSize / 2 + 0.004, 0.9, workspaceSize / 2 - 0.18 - 0.32)
    const markMaterial = new THREE.MeshBasicMaterial({
      map: osTextures[lane.runtime === 'windows' ? 'windows' : 'linux'],
      color: theme.mark,
      transparent: true,
      opacity: 0,
      depthWrite: false,
    })
    const mark = new THREE.Mesh(decalPlane, markMaterial)
    // NOTICE: on the +x side, the side the camera sees. Floor between two lanes on the +z side
    // is hidden behind the next lane's Workspace in this view.
    mark.rotation.order = 'YXZ'
    mark.rotation.set(-Math.PI / 2, Math.PI / 2, 0)
    mark.scale.setScalar(0.62)
    mark.position.set(workspaceSize / 2 + 0.95, 0.008, -0.3)
    mark.renderOrder = -1
    block.build.group.add(stencil, mark)
    return { block, stencilMaterial, markMaterial }
  })

  /** Decals land with the last part of their Workspace, and fade with it. */
  function animateDecals() {
    for (const { block, stencilMaterial, markMaterial } of decals) {
      const b = block.build
      const shown = clamp01((b.time.value - b.grown + 0.15) / 0.4) * (1 - b.fade.value * 0.85)
      stencilMaterial.opacity = 0.82 * shown
      markMaterial.opacity = theme.markOpacity * shown
    }
  }

  /* Devices: a simulator screen cycles through app frames while it streams. */

  const screens = blocks.filter(b => b.entity.kind === 'device').map((device, n) => {
    const material = new THREE.MeshBasicMaterial({ color: theme.base.screen })
    const screen = new THREE.Mesh(screenGeometry, material)
    screen.position.set(0.17, 0.83, 0)
    screen.visible = false
    device.build.group.add(screen)
    return { device, screen, material, level: 0, phase: n * 1.7 }
  })

  function animateScreens(time: number, dt: number) {
    for (const s of screens) {
      const on = s.device.build.state === 'built' ? 1 : 0
      s.level = options.still ? on : approach(s.level, on, dt, 4)
      s.screen.visible = s.level > 0.01
      s.screen.scale.set(1, s.level, s.level)
      s.material.color.setHSL((0.55 + Math.sin(time * 0.7 + s.phase) * 0.08 + 1) % 1, 0.75, 0.62, THREE.SRGBColorSpace)
    }
  }

  /* The gateway's mTLS rings: broken arcs that turn around the hub, one each way. */

  const gateway = byId.get('gateway')
  const rings = [
    { radius: 1.04, y: 0.42, arcs: 3, speed: 0.6, paint: 'gate' as Paint },
    { radius: 0.96, y: 0.86, arcs: 2, speed: -0.9, paint: 'env1' as Paint },
  ].map(({ radius, y, arcs, speed, paint }) => {
    const group = new THREE.Group()
    const sweep = (Math.PI * 2) / arcs * 0.62
    // A torus arc runs in the XY plane from angle 0 to `sweep` and is open at both ends: cap it there.
    const open = new THREE.TorusGeometry(radius, 0.045, 10, 48, sweep)
    const ends = [0, sweep].map(t => new THREE.Vector3(radius * Math.cos(t), radius * Math.sin(t), 0))
    const arc = withEndCaps(open, ends[0], ends[1], 0.045, 10).rotateX(Math.PI / 2)
    disposables.push(arc)
    for (let n = 0; n < arcs; n++) {
      const mesh = new THREE.Mesh(arc, plain(paint))
      mesh.rotation.y = (n / arcs) * Math.PI * 2
      group.add(mesh)
    }
    group.position.y = y
    group.scale.setScalar(0)
    gateway?.build.group.add(group)
    return { group, speed }
  })

  /** The rings open once the gateway has grown, and turn. */
  function animateRings(dt: number) {
    if (!gateway)
      return
    const g = gateway.build
    const s = smooth01((g.time.value - g.grown + 0.2) / 0.5)
    for (const ring of rings) {
      ring.group.scale.setScalar(s)
      if (!options.still)
        ring.group.rotation.y += dt * ring.speed
    }
  }

  /* The field: one build per plot, made while the browser is idle, nearest plot first. */

  const field: FieldEntry[] = []
  let crowdSize = 0
  for (const plot of planField()) {
    field.push({ plot, build: null, want: false, at: 0, crowd: crowdSize })
    crowdSize += plot.plot.crowd.length
  }

  /** Makes the build of a field plot, and starts it if the field is wanted already. */
  function buildPlot(entry: FieldEntry) {
    // Blocks of a plot start one after another over a few seconds, each with its own ghost.
    const spread = 2.6
    const entities = entry.plot.plot.entities
    const pieces = entities.flatMap((entity, n) => entityPieces(entity, coarse, entity.at, spread * (n / Math.max(1, entities.length - 1))))
    const build = makeBuild(pieces, coarse, false)
    build.group.position.set(entry.plot.origin.x, 0, entry.plot.origin.z)
    // Plots never move; skip their matrix updates every frame.
    build.group.updateMatrix()
    build.group.matrixAutoUpdate = false
    for (const child of build.group.children) {
      child.updateMatrix()
      child.matrixAutoUpdate = false
    }
    entry.build = build
    if (entry.want)
      startBuild(build, Math.max(entry.at, now()))
  }

  const requestIdle: (cb: IdleCallback) => number = window.requestIdleCallback
    ? cb => window.requestIdleCallback(cb)
    : cb => window.setTimeout(() => cb({ timeRemaining: () => 8 }), 40)
  let idleIndex = 0
  function buildFieldWhenIdle() {
    if (idleIndex >= field.length)
      return
    requestIdle((deadline) => {
      if (disposed)
        return
      // One plot per idle slice, and only when the slice has room, so the build never takes a frame.
      // Close to the field chapter, build anyway: a busy page may never offer a roomy slice.
      if (deadline.timeRemaining() > 8 || chapterIndex(chapter) >= chapterIndex('gateway'))
        buildPlot(field[idleIndex++])
      buildFieldWhenIdle()
    })
  }

  // The crowd: every agent of every field plot, and its beam, drawn as instanced meshes.
  const crowdGeometry = (() => {
    const pieces = agentParts('coder').map(part => ({ part, offset: origin, start: 0, ghost: 0, done: 0, pulse: [0, 0, 0] as [number, number, number] }))
    const { geometry, ranges } = piecesGeometry(pieces, coarse)
    const colors = geometry.attributes.color as THREE.BufferAttribute
    const c = new THREE.Color()
    for (const range of ranges) {
      // The body takes the instance colour; the visor and antenna stay dark.
      c.set(range.paint.startsWith('agent:') ? '#ffffff' : '#3f3f46')
      for (let i = range.start; i < range.start + range.count; i++)
        colors.setXYZ(i, c.r, c.g, c.b)
    }
    return geometry.scale(0.85, 0.85, 0.85)
  })()
  disposables.push(crowdGeometry)
  const crowdCapacity = Math.max(1, crowdSize)
  const crowd = new THREE.InstancedMesh(crowdGeometry, new THREE.MeshToonMaterial({ vertexColors: true, gradientMap }), crowdCapacity)
  const crowdBeams = new THREE.InstancedMesh(beamGeometry, new THREE.MeshBasicMaterial({ transparent: true, opacity: 0.5, depthWrite: false }), crowdCapacity)
  for (const mesh of [crowd, crowdBeams]) {
    mesh.frustumCulled = false
    mesh.instanceMatrix.setUsage(THREE.DynamicDrawUsage)
    scene.add(mesh)
  }
  {
    const c = new THREE.Color()
    for (const entry of field) {
      entry.plot.plot.crowd.forEach((a, n) => {
        c.set(agents[a.agent].color)
        crowd.setColorAt(entry.crowd + n, c)
        crowdBeams.setColorAt(entry.crowd + n, c)
      })
    }
  }

  const instance = new THREE.Matrix4()
  const instancePosition = new THREE.Vector3()
  const instanceScale = new THREE.Vector3()
  const instanceTarget = new THREE.Vector3()
  const hiddenInstance = new THREE.Matrix4().makeScale(0, 0, 0)
  const noRotation = new THREE.Quaternion()
  function poseCrowd(time: number) {
    for (const entry of field) {
      const build = entry.build
      const shown = !!build && build.state !== 'hidden'
      const o = entry.plot.origin
      const agentCount = entry.plot.plot.crowd.length
      entry.plot.plot.crowd.forEach((a, n) => {
        const index = entry.crowd + n
        /*
         * Agents fly in one after another as the plot's last blocks land, dropping from above
         * into their stations; a plot taken apart sends them up and away first, since the build
         * clock runs backwards.
         */
        const arrive = shown ? build.total * (0.5 + 0.4 * (n / Math.max(1, agentCount))) : 0
        const u = shown ? clamp01((build.time.value - arrive) / 0.45) : 0
        if (u <= 0) {
          crowd.setMatrixAt(index, hiddenInstance)
          crowdBeams.setMatrixAt(index, hiddenInstance)
          return
        }
        let p: Vec3
        let beam: number
        let target: Vec3
        if (a.mode === 'swarm') {
          const s = swarmPose(time, a.stations[0], a.k, a.n, a.radius)
          p = s
          beam = s.beam
          target = a.targets[0]
        }
        else {
          const g = glidePose(time, a.stations, a.phase)
          p = g
          beam = g.beam
          target = a.targets[g.station]
        }
        const e = smooth01(u)
        beam *= e
        instancePosition.set(p.x + o.x, p.y + (1 - e) * 1.6, p.z + o.z)
        instanceScale.setScalar((a.mode === 'swarm' ? 0.7 : 0.9) * Math.min(1, e * 1.4))
        instance.compose(instancePosition, noRotation, instanceScale)
        crowd.setMatrixAt(index, instance)
        if (beam > 0.05) {
          aimBeam(instance, beamFrom.set(p.x + o.x, p.y + 0.04, p.z + o.z), instanceTarget.set(target.x + o.x, target.y, target.z + o.z), 0.03 * beam)
          crowdBeams.setMatrixAt(index, instance)
        }
        else {
          crowdBeams.setMatrixAt(index, hiddenInstance)
        }
      })
    }
    crowd.instanceMatrix.needsUpdate = true
    crowdBeams.instanceMatrix.needsUpdate = true
  }

  /* The floor: one plate per cluster, flat colours, only the faces the camera sees. */

  const floor = (() => {
    const positions: number[] = []
    const indices: number[] = []
    /** Paint of each vertex, and its face: 0 on top, 1 on the left (+z), 2 on the right (+x). */
    const paints: { paint: Paint, face: number }[] = []
    const quad = (corners: number[][], paint: Paint, face: number) => {
      const first = positions.length / 3
      for (const c of corners) {
        positions.push(c[0], c[1], c[2])
        paints.push({ paint, face })
      }
      indices.push(first, first + 1, first + 2, first, first + 2, first + 3)
    }
    for (const plate of planFloor()) {
      for (const b of floorParts(plate.w, plate.d)) {
        const x0 = b.x - b.w / 2 + plate.x
        const x1 = b.x + b.w / 2 + plate.x
        const y0 = b.y - b.h / 2
        const y1 = b.y + b.h / 2
        const z0 = b.z - b.d / 2 + plate.z
        const z1 = b.z + b.d / 2 + plate.z
        quad([[x0, y1, z1], [x1, y1, z1], [x1, y1, z0], [x0, y1, z0]], b.paint, 0)
        // Tiles lie flat on the plate; their sides would never show.
        if (b.paint === 'tile')
          continue
        quad([[x0, y0, z1], [x1, y0, z1], [x1, y1, z1], [x0, y1, z1]], b.paint, 1)
        quad([[x1, y0, z1], [x1, y0, z0], [x1, y1, z0], [x1, y1, z1]], b.paint, 2)
      }
    }
    const geometry = new THREE.BufferGeometry()
    geometry.setAttribute('position', new THREE.Float32BufferAttribute(positions, 3))
    geometry.setAttribute('color', new THREE.Float32BufferAttribute(new Float32Array(positions.length), 3))
    geometry.setIndex(indices)
    const mesh = new THREE.Mesh(geometry, new THREE.MeshBasicMaterial({ vertexColors: true }))
    mesh.renderOrder = -2
    scene.add(mesh)
    return { mesh, paints }
  })()

  function paintFloor() {
    const colors = floor.mesh.geometry.attributes.color as THREE.BufferAttribute
    const cache = new Map<string, THREE.Color>()
    floor.paints.forEach(({ paint, face }, i) => {
      const key = `${paint}:${face}`
      let c = cache.get(key)
      if (!c) {
        c = new THREE.Color(paintColor(theme, paint))
        if (face > 0)
          c.multiplyScalar(theme.sides[face - 1])
        cache.set(key, c)
      }
      colors.setXYZ(i, c.r, c.g, c.b)
    })
    colors.needsUpdate = true
  }
  paintFloor()

  /* Chapters. */

  /**
   * Builds and takes apart blocks for a chapter. A connection always starts first, and the
   * block at its end starts as the line arrives; blocks leaving go in reverse build order.
   */
  function enterChapter(next: ChapterId, first = false) {
    const t = now()
    const forward = chapterIndex(next) >= chapterIndex(chapter)
    chapter = next
    const coming = blocks
      .filter(b => isPlaced(b.entity, next) && !isOn(b.build))
      .sort((a, b) => chapterIndex(a.entity.chapter) - chapterIndex(b.entity.chapter) || a.entity.order - b.entity.order)
    const starts = new Map<string, number>()
    for (const block of coming) {
      const e = block.entity
      let start = first
        ? 0.2 + (chapterIndex(e.chapter) - 1) * 0.45 + e.order * 0.12
        : 0.15 + (forward ? e.order * 0.16 : 0)
      const lead = e.after ? starts.get(e.after) : undefined
      if (lead !== undefined) {
        // After a connection, start as its line arrives; after a block, start once it has grown.
        const leader = byId.get(e.after!)!
        start = Math.max(start, lead + (leader.entity.kind === 'link' ? leadSeconds : leader.build.grown * 0.9))
      }
      starts.set(e.id, start)
      startBuild(block.build, t + start)
    }
    const going = blocks
      .filter(b => !isPlaced(b.entity, next) && isOn(b.build))
      .sort((a, b) => chapterIndex(b.entity.chapter) - chapterIndex(a.entity.chapter) || b.entity.order - a.entity.order)
    going.forEach((block, rank) => startRemove(block.build, t + rank * 0.035))

    const want = next === 'field'
    for (const entry of field) {
      if (want === entry.want)
        continue
      entry.want = want
      // Every setup builds in a wave from the center out, each a little out of step.
      entry.at = t + 0.4 + entry.plot.order * 0.06 + phaseOf(`${entry.plot.i},${entry.plot.j}`) * 0.25
      if (!entry.build)
        continue
      if (want)
        startBuild(entry.build, entry.at)
      else
        startRemove(entry.build, t + (field.length - entry.plot.order) * 0.008, 2.4)
    }
  }

  /* Camera and labels. */

  let viewport = { width: 1, height: 1 }
  const view = {
    target: new THREE.Vector3(cameraFrames.hero.target.x, cameraFrames.hero.target.y, cameraFrames.hero.target.z),
    logHalf: Math.log(cameraFrames.hero.halfHeight),
  }
  const goalTarget = new THREE.Vector3()

  function aimCamera(dt: number) {
    const { width, height } = viewport
    const aspect = width / Math.max(height, 1)
    const goal = cameraFrames[chapter]
    // The camera eases toward the chapter's frame on its own clock, like a game camera.
    const k = options.still ? 1 : 1 - Math.exp(-dt * 3.6)
    view.target.lerp(goalTarget.set(goal.target.x, goal.target.y, goal.target.z), k)
    view.logHalf += (Math.log(goal.halfHeight) - view.logHalf) * k
    const zoom = Math.exp(view.logHalf)
    // Narrow viewports keep the width of floor up close, and more of the height far out.
    const far = clamp01((zoom - 7) / 30)
    const halfHeight = zoom * Math.max(1, 1.6 / aspect) ** (1 - 0.6 * far)
    const halfWidth = halfHeight * aspect
    camera.left = -halfWidth
    camera.right = halfWidth
    camera.top = halfHeight
    camera.bottom = -halfHeight
    camera.updateProjectionMatrix()
    camera.position.copy(view.target).addScaledVector(viewDirection, 200)
    camera.lookAt(view.target)
    // Moving the camera left and down moves the focus right and up on screen.
    const shift = options.focusShift()
    camera.translateX(-halfWidth * 2 * shift.x)
    camera.translateY(-halfHeight * 2 * shift.y)
    camera.updateMatrixWorld()
  }

  const projected = new THREE.Vector3()
  /** A point of the scene in canvas pixels. */
  function project(x: number, y: number, z: number) {
    projected.set(x, y, z).project(camera)
    return { x: (projected.x + 1) / 2 * viewport.width, y: (1 - projected.y) / 2 * viewport.height }
  }

  /*
   * Labels of the blocks this chapter built, plus the hovered and highlighted ones. A label
   * that would overlap one placed before it is hidden, and narrow screens show none: the
   * text panel already names what is on the floor.
   */
  function placeLabels() {
    const wanted: { el: HTMLElement, x: number, y: number, rank: number }[] = []
    const roomy = viewport.width >= 640
    for (const block of blocks) {
      if (!block.tag)
        continue
      const e = block.entity
      const shown = roomy && block.build.state === 'built' && (e.chapter === chapter || hovered === block || !!highlighted?.has(e.kind))
      if (!shown) {
        setStyle(block.tag, 'opacity', '0')
        continue
      }
      const at = block.build.group.position
      const s = project(at.x, at.y + e.top + 0.35, at.z)
      wanted.push({ el: block.tag, x: s.x, y: s.y, rank: hovered === block ? -1 : e.order })
    }
    for (const { block, tag, start } of clients) {
      if (!roomy || chapter !== 'gateway' || block.build.state !== 'built') {
        setStyle(tag, 'opacity', '0')
        continue
      }
      const s = project(start.x, start.y + 0.4, start.z)
      wanted.push({ el: tag, x: s.x, y: s.y, rank: 100 + block.entity.order })
    }
    wanted.sort((a, b) => a.rank - b.rank)
    const placed: { l: number, r: number, t: number, b: number }[] = []
    for (const w of wanted) {
      const half = labelWidth(w.el) / 2 + 4
      const box = { l: w.x - half, r: w.x + half, t: w.y - 24, b: w.y }
      const clear = placed.every(p => box.r < p.l || box.l > p.r || box.b < p.t || box.t > p.b)
      setStyle(w.el, 'opacity', clear ? '1' : '0')
      if (!clear)
        continue
      placed.push(box)
      setStyle(w.el, 'transform', `translate(${Math.round(w.x)}px, ${Math.round(w.y)}px) translate(-50%, -100%)`)
    }
  }

  /* Picking. */

  // Pointer in normalized device coordinates; off the canvas when it is not over it.
  const pointer = new THREE.Vector2(9, 9)
  let pointerClient = { x: 0, y: 0 }
  const raycaster = new THREE.Raycaster()
  /*
   * Hover is picked only when the pointer moves. Picking every frame made the block under a
   * still pointer change while the camera moved, which switched the lane fade on and off.
   */
  let pickPending = false

  function pickBlock(): Block | null {
    if (Math.abs(pointer.x) > 1)
      return null
    raycaster.setFromCamera(pointer, camera)
    const targets = blocks.filter(b => b.build.state === 'built' && b.entity.kind !== 'link').map(b => b.build.solid)
    const hit = raycaster.intersectObjects(targets, false)[0]
    return hit ? blockOfMesh.get(hit.object as THREE.Mesh) ?? null : null
  }

  function setHovered(next: Block | null) {
    if (next !== hovered) {
      hovered = next
      canvas.style.cursor = hovered ? 'help' : ''
    }
    options.onHover?.(hovered ? { kind: hovered.entity.kind, label: hovered.entity.label } : null, pointerClient.x, pointerClient.y)
  }

  function onPointerMove(event: PointerEvent) {
    const rect = canvas.getBoundingClientRect()
    pointer.set((event.clientX - rect.left) / rect.width * 2 - 1, -((event.clientY - rect.top) / rect.height) * 2 + 1)
    pointerClient = { x: event.clientX - rect.left, y: event.clientY - rect.top }
    pickPending = true
    if (!running)
      draw()
  }

  function onPointerLeave() {
    pointer.set(9, 9)
    setHovered(null)
    if (!running)
      draw()
  }

  /* Loop. */

  function stats(): FloorStats {
    const counted = (kind: EntityKind) => blocks.filter(b => b.entity.kind === kind && landed(b.build)).length
    const plots = sumStats(field.filter(e => landed(e.build)).map(e => e.plot.plot.stats))
    return {
      repositories: counted('repository') + plots.repositories,
      worktrees: counted('worktree') + plots.worktrees,
      workspaces: counted('workspace') + plots.workspaces,
      agents: counted('agent') + plots.agents,
    }
  }

  let lastStats = ''
  let last = now()
  function draw() {
    const t = now()
    const dt = Math.min(0.1, t - last)
    last = t
    clock.value = options.still ? 0.5 : t
    // Without motion, agents and screens hold the pose of one fixed moment.
    const time = options.still ? 3 : t
    aimCamera(dt)
    placeLabels()
    if (pickPending) {
      pickPending = false
      setHovered(pickBlock())
    }
    for (const block of blocks)
      poseBlock(block, t)
    for (const entry of field) {
      if (entry.build)
        advance(entry.build, t)
    }
    animateAgents(time, dt)
    animateScreens(time, dt)
    animateDecals()
    animateSockets()
    animateRings(dt)
    poseCrowd(time)
    renderer.render(scene, camera)
    const s = stats()
    const key = JSON.stringify(s)
    if (key !== lastStats) {
      lastStats = key
      options.onStats?.(s)
    }
  }

  function loop() {
    draw()
    frame = running ? requestAnimationFrame(loop) : 0
  }

  function resize() {
    const { width, height } = canvas.getBoundingClientRect()
    viewport = { width, height }
    fitPixelRatio(width, height)
    renderer.setSize(width, height, false)
    draw()
  }

  canvas.addEventListener('pointermove', onPointerMove)
  canvas.addEventListener('pointerleave', onPointerLeave)

  enterChapter('hero', true)
  resize()
  buildFieldWhenIdle()

  return {
    setProgress(progress) {
      const next = chapterAt(progress)
      // The floor moves under the pointer while scrolling, so drop the hover until it moves again.
      if (hovered)
        setHovered(null)
      if (next !== chapter)
        enterChapter(next)
      // A stopped loop means the floor is out of view, unless motion is off and frames are drawn on demand.
      if (!running && options.still)
        draw()
    },
    setDark(dark) {
      theme = themes[dark ? 'dark' : 'light']
      fadeColor.value.set(theme.base.floor)
      for (const block of blocks) {
        paintBuild(block.build)
        if (block.ripple)
          (block.ripple.material as THREE.MeshBasicMaterial).color.set(theme.ghost)
      }
      for (const entry of field) {
        if (entry.build)
          paintBuild(entry.build)
      }
      paintFloor()
      for (const m of ghostMaterials) {
        m.color.set(theme.ghost)
        m.opacity = theme.ghostFill
      }
      for (const m of edgeMaterials)
        m.color.set(theme.ghost)
      for (const { markMaterial } of decals)
        markMaterial.color.set(theme.mark)
      for (const [paint, m] of plainMaterials)
        m.color.set(paintColor(theme, paint))
      draw()
    },
    highlight(kinds) {
      highlighted = kinds ? new Set(kinds) : null
      if (!running)
        draw()
    },
    resize,
    start() {
      if (running)
        return
      running = true
      last = now()
      loop()
    },
    stop() {
      running = false
      cancelAnimationFrame(frame)
    },
    dispose() {
      running = false
      disposed = true
      cancelAnimationFrame(frame)
      canvas.removeEventListener('pointermove', onPointerMove)
      canvas.removeEventListener('pointerleave', onPointerLeave)
      const geometries = new Set<THREE.BufferGeometry>()
      const materials = new Set<THREE.Material>()
      scene.traverse((o) => {
        if (o instanceof THREE.Mesh || o instanceof THREE.LineSegments) {
          geometries.add(o.geometry)
          materials.add(o.material as THREE.Material)
        }
      })
      geometries.forEach(g => g.dispose())
      materials.forEach(m => m.dispose())
      for (const d of disposables)
        d.dispose()
      scene.clear()
      for (const block of blocks)
        block.tag?.remove()
      for (const { tag } of clients)
        tag.remove()
      renderer.dispose()
    },
  }
}
