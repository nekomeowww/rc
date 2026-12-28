/*
 * Shader patches for the materials of a build. Each patch adds its attributes and uniforms in
 * front of a stock three.js shader and replaces one of its `#include` chunks.
 */
import type * as THREE from 'three'

import { partSeconds } from './motion'

/*
 * Growth: each part rises out of the floor from its base with a small overshoot and a pop in
 * width; a tube draws itself from its start to its end. A part that has not started is not
 * drawn. Playing `uTime` backwards takes the build apart.
 *
 * Light: a connection carries pulses of light along its length (`aPulse`: passes per second,
 * pulses at a time, phase), and a single shot of colour when something is sent along it now
 * (`uShot`: clock time, seconds, direction).
 *
 * Fade: a block not in focus blends toward the floor colour before it is lit, so it stays
 * opaque and never flickers between draw orders.
 */
const growVertex = /* glsl */`
attribute float aStart;
attribute float aBase;
attribute vec2 aCenter;
attribute float aAlong;
attribute vec3 aPulse;
attribute vec3 aGlowColor;
uniform float uTime;
varying float vGrow;
varying float vAlong;
varying vec3 vPulse;
varying vec3 vGlowColor;
`

const growBegin = /* glsl */`
#include <begin_vertex>
float g = clamp((uTime - aStart) / ${partSeconds.toFixed(3)}, 0.0, 1.0);
vAlong = aAlong;
vPulse = aPulse;
vGlowColor = aGlowColor;
if (aAlong < 0.0) {
  float u = g - 1.0;
  float e = g > 0.0 ? 1.0 + 2.4 * u * u * u + 1.4 * u * u : 0.0;
  transformed.y = aBase + (transformed.y - aBase) * e;
  transformed.xz = aCenter + (transformed.xz - aCenter) * mix(0.55, 1.0, clamp(e, 0.0, 1.1));
  vGrow = g;
}
else {
  vGrow = g * g * (3.0 - 2.0 * g);
}
`

const growVaryings = /* glsl */`
uniform float uClock;
uniform float uFade;
uniform vec3 uFadeColor;
uniform vec3 uShot;
uniform vec3 uShotColor;
varying float vGrow;
varying float vAlong;
varying vec3 vPulse;
varying vec3 vGlowColor;
`

const growColor = /* glsl */`
#include <color_fragment>
if (vGrow <= 0.0 || (vAlong >= 0.0 && vAlong > vGrow))
  discard;
diffuseColor.rgb = mix(diffuseColor.rgb, uFadeColor, uFade);
`

const growLight = /* glsl */`
if (vAlong >= 0.0) {
  float glow = 0.0;
  if (vPulse.x != 0.0) {
    float dir = sign(vPulse.x);
    float x = fract(dir * vAlong * vPulse.y - uClock * abs(vPulse.x) + vPulse.z);
    // A soft comet: a short head and a faint tail, never at full strength, so the lane glows rather than flashes.
    glow = 0.55 * (pow(x, 10.0) + 0.35 * pow(x, 3.0));
  }
  float s = (uClock - uShot.x) / uShot.y;
  float shot = 0.0;
  if (s > 0.0 && s < 1.0) {
    float head = uShot.z > 0.0 ? s : 1.0 - s;
    float d = vAlong - head;
    shot = exp(-d * d * 260.0) * smoothstep(0.0, 0.08, s) * smoothstep(1.0, 0.9, s);
  }
  outgoingLight = mix(outgoingLight, vGlowColor, clamp(glow, 0.0, 1.0) * (1.0 - uFade));
  outgoingLight = mix(outgoingLight, uShotColor, clamp(shot, 0.0, 1.0) * 0.85);
}
#include <opaque_fragment>
`

/* The ghost of a block fades in before its parts grow, shimmers, and fades out once they are done. */
const ghostVertex = /* glsl */`
attribute vec2 aGhost;
uniform float uTime;
varying float vGhost;
varying vec3 vWorld;
`

const ghostBegin = /* glsl */`
#include <begin_vertex>
vGhost = clamp((uTime - aGhost.x) / 0.2, 0.0, 1.0) * (1.0 - clamp((uTime - aGhost.y) / 0.35, 0.0, 1.0));
vWorld = (modelMatrix * vec4(transformed, 1.0)).xyz;
`

const ghostVaryings = /* glsl */`
uniform float uClock;
varying float vGhost;
varying vec3 vWorld;
`

const ghostColor = /* glsl */`
#include <color_fragment>
// A shimmer fixed to the world, so a ghost reads as a projection rather than a solid.
float shimmer = 0.7 + 0.3 * sin(vWorld.x * 2.3 + vWorld.z * 1.7 + vWorld.y * 4.0 - uClock * 2.4);
diffuseColor.a *= vGhost * shimmer;
if (diffuseColor.a < 0.004)
  discard;
`

/** Uniforms of the growth shader; shared objects, so one write reaches every material that holds them. */
export interface GrowUniforms {
  uTime: THREE.IUniform<number>
  uClock: THREE.IUniform<number>
  uFade: THREE.IUniform<number>
  uFadeColor: THREE.IUniform<THREE.Color>
  uShot: THREE.IUniform<THREE.Vector3>
  uShotColor: THREE.IUniform<THREE.Color>
}

export type GhostUniforms = Pick<GrowUniforms, 'uTime' | 'uClock'>

/** Patches a toon material to grow, carry light, and fade. */
export function applyGrowShader(material: THREE.Material, uniforms: GrowUniforms) {
  material.onBeforeCompile = (shader) => {
    Object.assign(shader.uniforms, uniforms)
    shader.vertexShader = growVertex + shader.vertexShader.replace('#include <begin_vertex>', growBegin)
    shader.fragmentShader = growVaryings + shader.fragmentShader
      .replace('#include <color_fragment>', growColor)
      .replace('#include <opaque_fragment>', growLight)
  }
  material.customProgramCacheKey = () => 'rc-grow'
}

/** Patches a basic mesh or line material to draw a ghost; `key` tells their programs apart. */
export function applyGhostShader(material: THREE.Material, key: string, uniforms: GhostUniforms) {
  material.onBeforeCompile = (shader) => {
    Object.assign(shader.uniforms, uniforms)
    shader.vertexShader = ghostVertex + shader.vertexShader.replace('#include <begin_vertex>', ghostBegin)
    shader.fragmentShader = ghostVaryings + shader.fragmentShader.replace('#include <color_fragment>', ghostColor)
  }
  material.customProgramCacheKey = () => key
}
