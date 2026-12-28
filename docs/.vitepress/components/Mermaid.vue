<script setup lang="ts">
/**
 * Draws a ```` ```mermaid ```` fence in the browser (see `markdown/mermaid.ts`).
 *
 * Node classes: a flowchart can colour nodes by rc concept without a `classDef`.
 * Write `class A,B workspace` or `A:::workspace`; mermaid 13 puts the class name on the
 * node's `<g>`, and the unscoped styles below paint it in light and dark mode:
 *
 *   repo       amber    Repository, parent PVC, Git remote mirror
 *   worktree   emerald  Worktree, child PVC
 *   workspace  violet   Workspace, Workspace Pod, rc-kube
 *   env        cyan     WorkspaceEnvironment, EnvSpec, revisions
 *   storage    blue     PVCs, archives, snapshots, object stores
 *   external   grey     things rc does not run
 *   gateway    rose     rc-data-plane-gateway, other entry points
 *   client     fuchsia  rcctl, SDKs, SSH clients
 *   device     lime     Devices, GPUs
 *
 * A `classDef` of the same name still wins: mermaid writes it as an inline style.
 *
 * Motion: an edge written as `A e1@--> B` with `e1@{ animate: true }` flows (mermaid's own
 * SMIL animation). When a diagram first scrolls into view, nodes fade in one after another
 * and solid edges draw themselves (animejs); dotted edges crawl slowly. Under
 * `prefers-reduced-motion: reduce` none of this runs and the SMIL animations are paused.
 *
 * Shape: nodes, clusters, sequence actors, and notes are soft filled tints with no outline
 * (the styles at the end of this file remove mermaid's strokes). Flowchart node rectangles
 * get rounded corners, and clusters slightly rounder ones.
 *
 * Node details: a node whose label or id names a glossary term gets that term's summary and
 * links (`glossary/mermaid.ts`). A fence written as ```` ```mermaid details=<name> ```` also
 * reads the node details that its page attached with `provideMermaidDetails`
 * (`shared/mermaidDetails.ts`); those win over the glossary. Nodes with details get a pointer cursor, keyboard focus, and a tooltip on hover and focus; a
 * click, tap, Enter, or Space opens their details in a DetailPopover (a popover on the
 * right on desktop, a bottom drawer on small screens).
 */
import type { FunctionalComponent, VNodeChild } from 'vue'

import { useData } from 'vitepress'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, shallowRef, useId, watch } from 'vue'

import type { MermaidDetailsSet } from './shared/mermaidDetails'

import { glossaryNodeDetails, mergeMermaidDetails, readMermaidNodes } from './glossary/mermaid'
import DetailPopover from './shared/DetailPopover.vue'
import { injectMermaidDetails } from './shared/mermaidDetails'

const props = defineProps<{
  /** Diagram source, percent-encoded by the `mermaidFences` markdown-it rule. */
  code: string
  /** Name of the node details that the page attached with `provideMermaidDetails`. */
  details?: string
}>()

const explicitDetails = injectMermaidDetails(props.details)
// Nodes that name a glossary term get its details too (`glossary/mermaid.ts`); they are read
// from the rendered SVG, so they are set after each render. Explicit details win.
const glossaryDetails = shallowRef<MermaidDetailsSet>()
const detailSet = computed(() => mergeMermaidDetails(explicitDetails, glossaryDetails.value))

const { isDark, page } = useData()

const source = computed(() => decodeURIComponent(props.code))
const svg = ref('')
const error = ref('')
const canvas = ref<HTMLElement>()
const baseId = `rc-mermaid-${useId().replace(/[^\w-]/g, '')}`

// NOTICE: these colours repeat `theme/rc.css` as hex values, because Mermaid derives shades
// from `themeVariables` and cannot read `hsl(var(--x))`. Neutral text and backgrounds follow
// `--foreground`, `--card`, and `--muted-foreground`; the tints follow `--rc-accent`
// (violet-500 `#8b5cf6` and its Tailwind neighbours). Edge label backgrounds match `--card`.
// Shapes have no outline, so node, cluster, actor, and note fills must stand apart from the
// canvas wash on their own: nodes are a step darker (light) or lighter (dark) than clusters.
// The border colours still draw decorative lines, such as a cylinder's rim.
const palettes = {
  light: {
    background: '#ffffff',
    primaryColor: '#ebe7f6',
    primaryBorderColor: '#c4b5fd',
    primaryTextColor: '#1e1b2e',
    secondaryColor: '#f5f3ff',
    secondaryBorderColor: '#c4b5fd',
    secondaryTextColor: '#1e1b2e',
    tertiaryColor: '#fcfbff',
    tertiaryBorderColor: '#e4defc',
    tertiaryTextColor: '#3f3a52',
    lineColor: '#9f86e8',
    textColor: '#27272a',
    edgeLabelBackground: '#ffffff',
    clusterBkg: '#f4f2fa',
    clusterBorder: '#ddd6fe',
    titleColor: '#6d28d9',
    noteBkgColor: '#f3efff',
    noteBorderColor: '#c4b5fd',
    noteTextColor: '#2e1065',
    actorBkg: '#ede9fe',
    actorBorder: '#a78bfa',
    actorTextColor: '#2e1065',
    actorLineColor: '#ddd6fe',
    signalColor: '#7c3aed',
    signalTextColor: '#27272a',
    labelBoxBkgColor: '#f5f3ff',
    labelBoxBorderColor: '#c4b5fd',
    labelTextColor: '#2e1065',
    loopTextColor: '#6d28d9',
    activationBkgColor: '#ede9fe',
    activationBorderColor: '#a78bfa',
  },
  dark: {
    background: '#131315',
    primaryColor: '#241e33',
    primaryBorderColor: '#4c3a7a',
    primaryTextColor: '#f4f4f5',
    secondaryColor: '#1d1829',
    secondaryBorderColor: '#4c3a7a',
    secondaryTextColor: '#f4f4f5',
    tertiaryColor: '#141218',
    tertiaryBorderColor: '#2e2645',
    tertiaryTextColor: '#d4d4d8',
    lineColor: '#9b84e6',
    textColor: '#e4e4e7',
    edgeLabelBackground: '#131315',
    clusterBkg: '#1a1722',
    clusterBorder: '#342a52',
    titleColor: '#c4b5fd',
    noteBkgColor: '#211b30',
    noteBorderColor: '#4c3a7a',
    noteTextColor: '#ede9fe',
    actorBkg: '#2a2240',
    actorBorder: '#7c5fd6',
    actorTextColor: '#f4f4f5',
    actorLineColor: '#3b2f5e',
    signalColor: '#a78bfa',
    signalTextColor: '#e4e4e7',
    labelBoxBkgColor: '#1d1829',
    labelBoxBorderColor: '#4c3a7a',
    labelTextColor: '#ede9fe',
    loopTextColor: '#c4b5fd',
    activationBkgColor: '#2e2645',
    activationBorderColor: '#7c5fd6',
  },
}

const reducedMotion = () => typeof window !== 'undefined'
  && window.matchMedia('(prefers-reduced-motion: reduce)').matches

let renders = 0
// The entrance plays once per diagram; a re-render after a theme toggle shows it at rest.
let entered = false
let observer: IntersectionObserver | undefined
let running: { cancel: () => unknown }[] = []

function stopMotion() {
  observer?.disconnect()
  observer = undefined
  running.forEach(animation => animation.cancel())
  running = []
}

/** Hides the parts the entrance reveals, and returns them in reveal order. */
function prepareEntrance(root: SVGSVGElement) {
  const position = (el: Element) => {
    const box = el.getBoundingClientRect()
    return box.top + box.left
  }
  // Flowchart nodes and clusters, or sequence participants, notes, and messages.
  const items = Array.from(root.querySelectorAll<SVGGElement>(
    'g.cluster, g.node, g.edgeLabel, g.participant, g.note-over, g.note-left, g.note-right, g.message',
  )).sort((a, b) => position(a) - position(b))
  // Solid flowchart edges draw themselves; dotted and SMIL-animated ones keep their dashes.
  const edges = Array.from(root.querySelectorAll<SVGGElement>('g.edge.edge-pattern-solid'))
    .filter(edge => !edge.querySelector('animate'))
    .sort((a, b) => position(a) - position(b))

  for (const el of items)
    el.style.opacity = '0'
  for (const edge of edges)
    edge.style.opacity = '0'

  return { items, edges }
}

async function playEntrance(items: SVGGElement[], edges: SVGGElement[]) {
  const { animate, stagger, createDrawable } = await import('animejs')
  const step = Math.min(70, 900 / Math.max(items.length, 1))

  running.push(animate(items, {
    opacity: [0, 1],
    duration: 420,
    delay: stagger(step),
    ease: 'outQuad',
  }))

  edges.forEach((edge, index) => {
    const line = edge.querySelector<SVGPathElement>('path:not(.marker)')
    const marker = edge.querySelector<SVGPathElement>('path.marker')
    if (!line)
      return
    const delay = 120 + index * step
    edge.style.opacity = '1'
    if (marker)
      marker.style.opacity = '0'
    const [drawable] = createDrawable(line)
    running.push(animate(drawable, {
      draw: ['0 0', '0 1'],
      duration: 520,
      delay,
      ease: 'inOutQuad',
      onComplete: () => {
        // Give the path back its plain solid stroke, as mermaid drew it.
        line.removeAttribute('pathLength')
        line.removeAttribute('stroke-dasharray')
        line.removeAttribute('stroke-dashoffset')
        line.style.removeProperty('stroke-linecap')
      },
    }))
    if (marker) {
      running.push(animate(marker, {
        opacity: [0, 1],
        duration: 200,
        delay: delay + 420,
        ease: 'outQuad',
      }))
    }
  })
}


// NOTICE: radii in SVG user units, which match CSS pixels at the diagram's natural size.
const NODE_RADIUS = 8
const CLUSTER_RADIUS = 6

/** Rounds flowchart node and cluster rectangles that mermaid drew with square corners. */
function roundCorners(root: SVGSVGElement) {
  const round = (selector: string, radius: number) => {
    for (const rect of Array.from(root.querySelectorAll<SVGRectElement>(selector))) {
      if (rect.getAttribute('rx'))
        continue
      rect.setAttribute('rx', String(radius))
      rect.setAttribute('ry', String(radius))
    }
  }
  round('g.node > rect', NODE_RADIUS)
  round('g.cluster > rect', CLUSTER_RADIUS)
}

/** Renders a render function from the node details. */
const RenderFn: FunctionalComponent<{ render: () => VNodeChild }> = props => props.render() as ReturnType<FunctionalComponent>

const figure = ref<HTMLElement>()
const activeId = ref<string>()
const activeEl = shallowRef<SVGGElement | null>(null)
const detailOpen = ref(false)
const tip = ref<{ text: string, x: number, y: number }>()
const tipId = `${baseId}-tip`
const activeDetail = computed(() => activeId.value ? detailSet.value?.nodes[activeId.value] : undefined)

function showTip(el: SVGGElement, text: string) {
  if (detailOpen.value || !figure.value)
    return
  const box = el.getBoundingClientRect()
  const frame = figure.value.getBoundingClientRect()
  tip.value = {
    text,
    x: box.left + box.width / 2 - frame.left + figure.value.scrollLeft,
    y: box.top - frame.top,
  }
}

function hideTip() {
  tip.value = undefined
}

function toggleDetail(id: string, el: SVGGElement) {
  hideTip()
  if (detailOpen.value && activeId.value === id) {
    detailOpen.value = false
    return
  }
  activeId.value = id
  activeEl.value = el
  detailOpen.value = true
}

// The hover ring sits this far outside the node (the site's 2px outline offset) and is this
// thick, in SVG user units.
const RING_OFFSET = 2
const RING_WIDTH = 2

/*
 * Adds a hover ring around a node rectangle: a second `<rect>` with the node's corner radius
 * grown by the offset. NOTICE: a CSS `outline` on an SVG `<rect>` ignores `rx`, so it drew
 * square corners around the rounded nodes. At rest the ring is transparent and scaled onto
 * the node's edge; on hover it grows out to the offset and takes the accent colour, as the
 * site's outline does (`--rc-outline-transition`).
 */
function addHoverRing(el: SVGGElement) {
  const rect = el.querySelector<SVGRectElement>(':scope > rect')
  if (!rect || el.querySelector(':scope > .rc-mermaid-ring'))
    return false
  const num = (name: string) => Number.parseFloat(rect.getAttribute(name) ?? '0') || 0
  const [x, y, width, height, rx] = [num('x'), num('y'), num('width'), num('height'), num('rx')]
  if (!width || !height)
    return false
  const grow = RING_OFFSET + RING_WIDTH / 2
  const ring = document.createElementNS('http://www.w3.org/2000/svg', 'rect')
  ring.classList.add('rc-mermaid-ring')
  ring.setAttribute('x', String(x - grow))
  ring.setAttribute('y', String(y - grow))
  ring.setAttribute('width', String(width + grow * 2))
  ring.setAttribute('height', String(height + grow * 2))
  ring.setAttribute('rx', String(rx + grow))
  ring.setAttribute('ry', String(rx + grow))
  ring.setAttribute('aria-hidden', 'true')
  ring.style.setProperty('--rc-ring-sx', String(width / (width + grow * 2)))
  ring.style.setProperty('--rc-ring-sy', String(height / (height + grow * 2)))
  rect.before(ring)
  return true
}

/** Makes the nodes that have details focusable and interactive. */
function attachDetails(root: SVGSVGElement) {
  detailOpen.value = false
  activeEl.value = null
  glossaryDetails.value = glossaryNodeDetails(readMermaidNodes(root), page.value.relativePath)
  const details = detailSet.value
  if (!details)
    return
  for (const el of Array.from(root.querySelectorAll<SVGGElement>('g.node[data-id]'))) {
    const id = el.dataset.id ?? ''
    const detail = details.nodes[id]
    if (!detail)
      continue
    el.classList.add('rc-mermaid-has-details')
    if (addHoverRing(el))
      el.classList.add('has-ring')
    el.setAttribute('tabindex', '0')
    el.setAttribute('role', 'button')
    el.setAttribute('aria-haspopup', 'dialog')
    el.setAttribute('aria-label', detail.title)
    el.setAttribute('aria-describedby', tipId)
    el.addEventListener('pointerenter', (event: PointerEvent) => {
      if (event.pointerType === 'mouse')
        showTip(el, detail.tooltip)
    })
    el.addEventListener('pointerleave', hideTip)
    el.addEventListener('focus', () => {
      if (el.matches(':focus-visible'))
        showTip(el, detail.tooltip)
    })
    el.addEventListener('blur', hideTip)
    el.addEventListener('click', () => toggleDetail(id, el))
    el.addEventListener('keydown', (event: KeyboardEvent) => {
      if (event.key !== 'Enter' && event.key !== ' ')
        return
      event.preventDefault()
      toggleDetail(id, el)
    })
  }
}

async function decorate() {
  await nextTick()
  const root = canvas.value?.querySelector('svg')
  if (!root)
    return

  roundCorners(root)
  attachDetails(root)

  if (reducedMotion()) {
    root.pauseAnimations?.()
    return
  }
  if (entered || typeof IntersectionObserver === 'undefined')
    return

  const { items, edges } = prepareEntrance(root)
  observer = new IntersectionObserver((entries) => {
    if (!entries.some(entry => entry.isIntersecting))
      return
    observer?.disconnect()
    entered = true
    playEntrance(items, edges).catch(() => {
      // Never leave a diagram hidden because the animation library failed to load.
      for (const el of [...items, ...edges])
        el.style.opacity = '1'
    })
  }, { threshold: 0.25 })
  observer.observe(root)
}

async function draw() {
  const current = ++renders
  try {
    // Imported on mount, so neither SSR nor pages without diagrams load Mermaid.
    const { default: mermaid } = await import('mermaid')
    const result = await mermaid.render(`${baseId}-${current}`, source.value, {
      config: {
        theme: 'base',
        securityLevel: 'strict',
        // Sequence diagrams default to wide actor columns; these keep a four-actor diagram
        // inside the article column at its natural size instead of scaling its text down.
        sequence: {
          actorMargin: 36,
          width: 150,
          messageMargin: 32,
          mirrorActors: false,
          diagramMarginX: 12,
          diagramMarginY: 12,
          wrap: true,
        },
        fontFamily: 'ui-sans-serif, system-ui, -apple-system, "Segoe UI", sans-serif',
        themeVariables: {
          ...(isDark.value ? palettes.dark : palettes.light),
          fontFamily: 'ui-sans-serif, system-ui, -apple-system, "Segoe UI", sans-serif',
          fontSize: '14px',
        },
      },
    })
    // A newer render (a theme toggle while this one ran) wins.
    if (current !== renders)
      return
    stopMotion()
    // A re-render replaces a diagram already on the page, so it appears at rest.
    if (svg.value)
      entered = true
    svg.value = result.svg
    error.value = ''
    await decorate()
  }
  catch (err) {
    if (current !== renders)
      return
    error.value = err instanceof Error ? err.message : String(err)
  }
}

onMounted(draw)
watch(isDark, draw)
onBeforeUnmount(stopMotion)
</script>

<template>
  <figure ref="figure" class="rc-mermaid not-prose" :class="{ 'has-details': detailSet }">
    <div v-if="svg" ref="canvas" class="rc-mermaid-canvas" role="presentation" v-html="svg" />
    <div v-else-if="error" class="rc-mermaid-error">
      <p>
        <span class="i-lucide-triangle-alert" aria-hidden="true" />
        Could not render this diagram: {{ error }}
      </p>
      <pre><code>{{ source }}</code></pre>
    </div>
    <div v-else class="rc-mermaid-loading" aria-busy="true">
      <span class="i-lucide-workflow" aria-hidden="true" />
      <span class="sr-only">Loading diagram</span>
    </div>

    <template v-if="detailSet">
      <div
        :id="tipId"
        class="rc-mermaid-tip"
        role="tooltip"
        :class="{ 'is-visible': tip }"
        :style="tip ? { left: `${tip.x}px`, top: `${tip.y}px` } : undefined"
      >
        {{ tip?.text }}
      </div>
      <DetailPopover
        v-if="activeDetail"
        v-model:open="detailOpen"
        :reference="activeEl"
        :title="activeDetail.title"
        :close-label="detailSet.labels.close"
        :width="detailSet.width"
      >
        <template v-if="activeDetail.header" #header>
          <RenderFn :render="activeDetail.header" />
        </template>
        <RenderFn :render="activeDetail.body" />
      </DetailPopover>
    </template>
  </figure>
</template>

<style scoped>
.rc-mermaid {
  margin: 1.5rem 0;
  padding: 1.25rem;
  border-radius: 0.875rem;
  /* No frame: a faint violet wash and a dot grid set the canvas apart from the page. */
  background:
    radial-gradient(circle at 1px 1px, hsl(var(--rc-accent) / 0.1) 1px, transparent 0) 0 0 / 16px 16px,
    radial-gradient(120% 80% at 0% 0%, hsl(var(--rc-accent) / 0.035), transparent 60%),
    hsl(var(--rc-accent) / 0.015);
  overflow-x: auto;
}

.rc-mermaid.has-details {
  position: relative;
}

.rc-mermaid-tip {
  position: absolute;
  z-index: 5;
  max-width: 16rem;
  padding: 0.375rem 0.625rem;
  border-radius: 0.5rem;
  background: hsl(var(--foreground));
  color: hsl(var(--background));
  font-size: 0.75rem;
  line-height: 1.45;
  text-align: center;
  pointer-events: none;
  opacity: 0;
  transform: translate(-50%, calc(-100% - 6px));
  transition: opacity 0.12s ease;
}

.rc-mermaid-tip:not(.is-visible) {
  visibility: hidden;
}

.rc-mermaid-tip.is-visible {
  opacity: 1;
}

@media (prefers-reduced-motion: reduce) {
  .rc-mermaid-tip {
    transition: none;
  }
}

.rc-mermaid-canvas :deep(svg) {
  display: block;
  margin: 0 auto;
  height: auto;
}

.rc-mermaid-loading {
  display: flex;
  align-items: center;
  justify-content: center;
  min-height: 8rem;
  font-size: 1.5rem;
  color: hsl(var(--rc-accent-text) / 0.5);
}

.rc-mermaid-error p {
  display: flex;
  align-items: center;
  gap: 0.5rem;
  margin: 0 0 0.75rem;
  font-size: 0.875rem;
  color: hsl(var(--muted-foreground));
}

.rc-mermaid-error pre {
  margin: 0;
  font-size: 0.8125rem;
  white-space: pre;
}
</style>

<style>
/*
 * No outlines. Mermaid strokes a shape body with a theme border colour (`stroke="var(--_nb)"`
 * on a node, `var(--_cs)` on a cluster, `var(--_ar)` on a sequence actor, `var(--_no)` on a
 * note, `var(--_l)` around an edge label); these rules remove those strokes so every shape is a
 * filled tint and an edge label is a plain chip on the line. A node body is the
 * element filled with `var(--_mb)`; a decorative path, such as a cylinder's rim, has
 * `fill="none"` and keeps a faint line so the shape still reads.
 */
.rc-mermaid [fill='var(--_mb)'][stroke='var(--_nb)'],
.rc-mermaid [stroke='var(--_cs)'],
.rc-mermaid [stroke='var(--_ar)'],
.rc-mermaid [stroke='var(--_no)'],
.rc-mermaid g.edgeLabel > rect {
  stroke: none;
}

.rc-mermaid [fill='none'][stroke='var(--_nb)'] {
  stroke-opacity: 0.5;
}

/*
 * Node classes (see the comment at the top of the script). Unscoped, because the SVG comes
 * from `v-html` and dark mode is a class on `<html>`. Each class only sets three custom
 * properties; the rules after the list paint mermaid's shapes with them. The fills are soft
 * tints a step stronger than a cluster's background, so a node stands apart without a border.
 */
.rc-mermaid g.node.repo { --rc-node-fill: #fef3c7; --rc-node-stroke: #f59e0b; --rc-node-text: #78350f; }
.rc-mermaid g.node.worktree { --rc-node-fill: #d1fae5; --rc-node-stroke: #10b981; --rc-node-text: #064e3b; }
.rc-mermaid g.node.workspace { --rc-node-fill: #e4dcfe; --rc-node-stroke: #7c3aed; --rc-node-text: #3b0764; }
.rc-mermaid g.node.env { --rc-node-fill: #cffafe; --rc-node-stroke: #06b6d4; --rc-node-text: #164e63; }
.rc-mermaid g.node.storage { --rc-node-fill: #dbeafe; --rc-node-stroke: #3b82f6; --rc-node-text: #1e3a8a; }
.rc-mermaid g.node.external { --rc-node-fill: #e4e4e7; --rc-node-stroke: #71717a; --rc-node-text: #3f3f46; }
.rc-mermaid g.node.gateway { --rc-node-fill: #ffe4e6; --rc-node-stroke: #f43f5e; --rc-node-text: #881337; }
.rc-mermaid g.node.client { --rc-node-fill: #fae8ff; --rc-node-stroke: #d946ef; --rc-node-text: #701a75; }
.rc-mermaid g.node.device { --rc-node-fill: #ecfccb; --rc-node-stroke: #84cc16; --rc-node-text: #365314; }

.dark .rc-mermaid g.node.repo { --rc-node-fill: #3a2a0c; --rc-node-stroke: #d97706; --rc-node-text: #fde68a; }
.dark .rc-mermaid g.node.worktree { --rc-node-fill: #0c3429; --rc-node-stroke: #059669; --rc-node-text: #a7f3d0; }
.dark .rc-mermaid g.node.workspace { --rc-node-fill: #33245e; --rc-node-stroke: #8b5cf6; --rc-node-text: #ede9fe; }
.dark .rc-mermaid g.node.env { --rc-node-fill: #0b3240; --rc-node-stroke: #0891b2; --rc-node-text: #a5f3fc; }
.dark .rc-mermaid g.node.storage { --rc-node-fill: #15264d; --rc-node-stroke: #3b82f6; --rc-node-text: #bfdbfe; }
.dark .rc-mermaid g.node.external { --rc-node-fill: #27272c; --rc-node-stroke: #71717a; --rc-node-text: #d4d4d8; }
.dark .rc-mermaid g.node.gateway { --rc-node-fill: #3d1321; --rc-node-stroke: #e11d48; --rc-node-text: #fecdd3; }
.dark .rc-mermaid g.node.client { --rc-node-fill: #39133e; --rc-node-stroke: #c026d3; --rc-node-text: #f5d0fe; }
.dark .rc-mermaid g.node.device { --rc-node-fill: #213410; --rc-node-stroke: #65a30d; --rc-node-text: #d9f99d; }

.rc-mermaid g.node:is(.repo, .worktree, .workspace, .env, .storage, .external, .gateway, .client, .device) [fill='var(--_mb)'] {
  fill: var(--rc-node-fill);
}

/* A decorative line inside a classed node, such as a cylinder's rim, takes the class colour. */
.rc-mermaid g.node:is(.repo, .worktree, .workspace, .env, .storage, .external, .gateway, .client, .device) [fill='none'][stroke='var(--_nb)'] {
  stroke: var(--rc-node-stroke);
}

.rc-mermaid g.node:is(.repo, .worktree, .workspace, .env, .storage, .external, .gateway, .client, .device) text {
  fill: var(--rc-node-text);
}

/* Nodes with details (see the comment at the top of the script). */
.rc-mermaid g.node.rc-mermaid-has-details {
  cursor: pointer;
  outline: none;
}

.rc-mermaid g.node.rc-mermaid-has-details > rect {
  outline: 2px solid transparent;
  outline-offset: 0;
  transition: var(--rc-outline-transition);
}

/* Hover marks the node with an outline; shadows are kept for floating surfaces. */
.rc-mermaid g.node.rc-mermaid-has-details:not(.has-ring):hover > rect {
  outline-color: hsl(var(--rc-accent) / 0.75);
  outline-offset: 2px;
}

/* A rounded node gets a ring instead (`addHoverRing`), so the mark follows its corners. */
.rc-mermaid g.node.has-ring > rect:not(.rc-mermaid-ring) {
  outline: none;
}

.rc-mermaid .rc-mermaid-ring {
  fill: none;
  stroke: transparent;
  stroke-width: 2px;
  vector-effect: non-scaling-stroke;
  pointer-events: none;
  transform-box: fill-box;
  transform-origin: center;
  transform: scale(var(--rc-ring-sx, 1), var(--rc-ring-sy, 1));
  transition: stroke 0.15s ease, transform 0.15s ease;
}

.rc-mermaid g.node.has-ring:hover > .rc-mermaid-ring {
  stroke: hsl(var(--rc-accent) / 0.75);
  transform: none;
}

.rc-mermaid g.node.rc-mermaid-has-details:focus-visible > rect {
  stroke: hsl(var(--rc-accent));
  stroke-width: 3px;
}

@media (prefers-reduced-motion: reduce) {
  .rc-mermaid g.node.rc-mermaid-has-details > rect,
  .rc-mermaid .rc-mermaid-ring {
    transition: none;
  }
}

/* Dotted edges (`-.->`) and dashed sequence replies (`-->>`) crawl slowly forward. */
@keyframes rc-mermaid-dash {
  to {
    stroke-dashoffset: -12;
  }
}

.rc-mermaid g.edge.edge-pattern-dotted path:not(.marker) {
  animation: rc-mermaid-dash 1.6s linear infinite;
}

.rc-mermaid line.messageLine1 {
  animation: rc-mermaid-dash 2.4s linear infinite;
}

@media (prefers-reduced-motion: reduce) {
  .rc-mermaid g.edge.edge-pattern-dotted path:not(.marker),
  .rc-mermaid line.messageLine1 {
    animation: none;
  }
}
</style>
