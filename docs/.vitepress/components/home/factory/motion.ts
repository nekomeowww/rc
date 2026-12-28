/**
 * Motion of the factory floor, as pure functions of time.
 *
 * A block is built the way a strategy game builds: a ghost of the finished block appears
 * first, then its parts grow out of the floor one after another, bottom first, each with a
 * small overshoot; a connection draws itself from its start to its end. Taking a block away
 * plays the same build backwards. Agents glide between the Workspaces they work through and
 * hover beside each one while they work; light travels inside the connections.
 */

export interface Vec3 {
  x: number
  y: number
  z: number
}

/** A cubic Bezier curve by its four control points. */
export type Bezier = [Vec3, Vec3, Vec3, Vec3]

/* Easing. */

function clamp01(t: number) {
  return Math.min(1, Math.max(0, t))
}

function smoothstep(t: number) {
  const u = clamp01(t)
  return u * u * (3 - 2 * u)
}

/** Smoother than smoothstep: zero velocity and zero acceleration at both ends. */
export function smootherstep(t: number) {
  const u = clamp01(t)
  return u * u * u * (u * (u * 6 - 15) + 10)
}

/** An ease out with a small overshoot, so a part pops into place rather than stopping dead. */
export function easeOutBack(t: number, overshoot = 1.4) {
  const u = clamp01(t) - 1
  return 1 + (overshoot + 1) * u * u * u + overshoot * u * u
}

/* Building a block. */

/** Seconds the ghost shows on its own before the first part grows. */
export const ghostLead = 0.25

/** Seconds one part takes to grow. */
export const partSeconds = 0.42

/** Seconds between the first and the last part of a block starting to grow, at most. */
export const maxBuildSpread = 0.9

/** When part `index` of `count` starts to grow, in seconds from the start of the build. */
export function partStart(index: number, count: number): number {
  if (count <= 1)
    return ghostLead
  const spread = Math.min(maxBuildSpread, 0.12 * (count - 1))
  return ghostLead + (index / (count - 1)) * spread
}

/** Seconds a block of `count` parts takes to build. */
export function buildSeconds(count: number): number {
  return partStart(count - 1, count) + partSeconds
}

/* Agents: gliding between Workspaces, committing, and swarming. */

/** Seconds an agent works at one station, and seconds it takes to glide to the next. */
export const dwellSeconds = 6.5
export const travelSeconds = 2

/** When, into its stay at its first station, an agent commits. */
const commitOffset = dwellSeconds * 0.7

/** Seconds of one round of `stations`: an agent commits once per round. */
function commitCycle(stations: number): number {
  return (dwellSeconds + travelSeconds) * Math.max(1, stations)
}

export interface GlidePose extends Vec3 {
  /** The station it is at, or the one it is leaving. */
  station: number
  /** How strongly it works on the station's Workspace, from 0 (gliding) to 1. */
  beam: number
  /** Its velocity direction while it glides, for leaning into the motion. */
  heading: Vec3
  /** How far into a glide it is, from 0 to 1, or 0 while it works. */
  travel: number
}

function drift(t: number, phase: number): Vec3 {
  return {
    x: Math.sin(t * 0.7 + phase) * 0.07,
    y: Math.sin(t * 1.1 + phase * 1.7) * 0.05,
    z: Math.cos(t * 0.53 + phase * 1.3) * 0.07,
  }
}

/**
 * An agent `t` seconds into its work: it hovers at each station in turn, drifting a little
 * while its beam works on the Workspace there, then glides to the next one on a low arc.
 */
export function glidePose(t: number, stations: Vec3[], phase = 0): GlidePose {
  const d = drift(t, phase)
  const still = { x: 0, y: 0, z: 0 }
  if (stations.length <= 1) {
    const s = stations[0] ?? still
    return { x: s.x + d.x, y: s.y + d.y, z: s.z + d.z, station: 0, beam: 1, heading: still, travel: 0 }
  }
  const leg = dwellSeconds + travelSeconds
  const cycle = leg * stations.length
  const c = (((t + phase) % cycle) + cycle) % cycle
  const i = Math.floor(c / leg)
  const local = c - i * leg
  const a = stations[i]
  if (local < dwellSeconds) {
    const beam = smoothstep(local / 0.5) * smoothstep((dwellSeconds - local) / 0.5)
    return { x: a.x + d.x, y: a.y + d.y, z: a.z + d.z, station: i, beam, heading: still, travel: 0 }
  }
  const b = stations[(i + 1) % stations.length]
  const u = (local - dwellSeconds) / travelSeconds
  const e = smootherstep(u)
  const lift = Math.sin(Math.PI * u) * 0.45
  const len = Math.hypot(b.x - a.x, b.z - a.z) || 1
  return {
    x: a.x + (b.x - a.x) * e + d.x,
    y: a.y + (b.y - a.y) * e + lift + d.y,
    z: a.z + (b.z - a.z) * e + d.z,
    station: i,
    beam: 0,
    heading: { x: (b.x - a.x) / len, y: 0, z: (b.z - a.z) / len },
    travel: u,
  }
}

/** Clock time of the latest commit an agent has made at `t`, or null before its first. */
export function lastCommitAt(t: number, stations: number, phase = 0): number | null {
  const cycle = commitCycle(stations)
  const k = Math.floor((t + phase - commitOffset) / cycle)
  return k < 0 ? null : k * cycle + commitOffset - phase
}

/** Commits on a Worktree at `t`, as a stack that empties when it is full. */
export function commitsAt(t: number, stations: number, phase = 0, stack = 3): number {
  const cycle = commitCycle(stations)
  const drops = Math.floor((t + phase - commitOffset) / cycle) + 1
  return Math.max(0, drops) % (stack + 1)
}

/**
 * Agent `k` of a swarm of `n` working on one Workspace: they circle it on two heights, and
 * now and then one drifts in toward the roof to work and back out.
 */
export function swarmPose(t: number, center: Vec3, k: number, n: number, radius: number): Vec3 & { beam: number } {
  const ring = k % 2
  const angle = (k / n) * Math.PI * 2 + t * (ring ? 0.22 : -0.17)
  const dart = smoothstep(Math.sin(t * 0.45 + k * 2.1) * 2 - 1)
  const r = radius * (ring ? 1.25 : 1) * (1 - dart * 0.4)
  return {
    x: center.x + Math.cos(angle) * r,
    y: center.y + 0.7 + ring * 0.45 + Math.sin(t * 1.1 + k) * 0.05 - dart * 0.2,
    z: center.z + Math.sin(angle) * r,
    beam: dart,
  }
}



/* Curves. */

/** A straight connection, as a curve. */
export function straight(a: Vec3, b: Vec3): Bezier {
  const at = (u: number) => ({ x: a.x + (b.x - a.x) * u, y: a.y + (b.y - a.y) * u, z: a.z + (b.z - a.z) * u })
  return [a, at(1 / 3), at(2 / 3), b]
}

/** The point a fraction `u` along a curve, clamped to its ends. */
export function bezierPoint([p0, p1, p2, p3]: Bezier, u: number): Vec3 {
  const t = clamp01(u)
  const s = 1 - t
  const a = s * s * s
  const b = 3 * s * s * t
  const c = 3 * s * t * t
  const d = t * t * t
  return {
    x: a * p0.x + b * p1.x + c * p2.x + d * p3.x,
    y: a * p0.y + b * p1.y + c * p2.y + d * p3.y,
    z: a * p0.z + b * p1.z + c * p2.z + d * p3.z,
  }
}
