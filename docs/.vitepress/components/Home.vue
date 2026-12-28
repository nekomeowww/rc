<script setup lang="ts">
import { useData, withBase } from 'vitepress'
import { computed, ref } from 'vue'

interface LinkCard {
  icon: string
  title: string
  details: string
  link: string
  badge?: string
}

interface Step {
  label: string
  command: string
}

interface FooterLink {
  text: string
  link: string
}

const { theme, frontmatter } = useData()

const hero = computed(() => frontmatter.value.hero ?? {})
const buttons = computed(() => theme.value.homepage?.buttons ?? [])
const features = computed<LinkCard[]>(() => frontmatter.value.features ?? [])
const quickstart = computed(() => frontmatter.value.quickstart ?? {})
const steps = computed<Step[]>(() => quickstart.value.steps ?? [])
const connect = computed<LinkCard[]>(() => frontmatter.value.connect ?? [])
const footer = computed(() => frontmatter.value.footer ?? {})
const footerLinks = computed<FooterLink[]>(() => footer.value.links ?? [])
const labels = computed<Record<string, string>>(() => frontmatter.value.blocks ?? {})

function isExternal(link: string) {
  return /^https?:/.test(link)
}

function href(link: string) {
  return isExternal(link) ? link : withBase(link)
}

const copied = ref('')

async function copy(text: string) {
  try {
    await navigator.clipboard.writeText(text)
    copied.value = text
    setTimeout(() => {
      if (copied.value === text)
        copied.value = ''
    }, 1600)
  }
  catch {
    // Clipboard access can be denied (insecure context, permissions); the text stays selectable.
  }
}

/*
 * The hero illustration: rc's resources as blocks on a cluster plate, drawn in a 2:1
 * isometric projection. A grid point (x, y, z) lands at screen ((x - y) * A, (x + y) * A / 2 - z * H).
 */
const A = 44
const H = 42

interface Point { x: number, y: number }

function project(x: number, y: number, z: number): Point {
  return { x: (x - y) * A, y: ((x + y) * A) / 2 - z * H }
}

type Tone = 'plate' | 'block' | 'env' | 'accent'

interface Box {
  id: string
  x: number
  y: number
  z: number
  w: number
  d: number
  h: number
  tone: Tone
  icon?: string
  label?: { at: [number, number, number], side: 'up' | 'down' | 'left' | 'right' }
}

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

function polygon(points: Point[]) {
  return points.map(p => `${p.x.toFixed(1)},${p.y.toFixed(1)}`).join(' ')
}

const shapes = boxes.map((box) => {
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

const gridLines = (() => {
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

const conveyorPaths = conveyors.map(path => polygon(path.map(([x, y]) => project(x, y, 0))))

/* The agent drives the Workspace below it. */
const tether = polygon([project(3.9, 1.6, 1.45), project(3.9, 1.6, 1.95)])

const viewBox = (() => {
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
function place(p: Point) {
  return {
    left: `${(((p.x - viewBox.x) / viewBox.w) * 100).toFixed(2)}%`,
    top: `${(((p.y - viewBox.y) / viewBox.h) * 100).toFixed(2)}%`,
  }
}

const decals = shapes.filter(s => s.icon).map(s => ({
  id: s.id,
  icon: s.icon!,
  tone: s.tone,
  style: {
    ...place(s.center),
    '--decal': unitsToCqw(s.size * A * 0.62),
  },
}))

const tags = shapes.filter(s => s.label).map(s => ({
  id: s.id,
  side: s.label!.side,
  style: place(project(...s.label!.at)),
}))

const stageStyle = {
  'aspectRatio': `${viewBox.w} / ${viewBox.h}`,
  '--rc-drop': unitsToCqw(28),
  '--rc-hover': unitsToCqw(7),
}

const order = ['plate', 'repository', 'worktreeA', 'worktreeB', 'environment', 'workspace', 'agent']
function delay(id: string) {
  return `${order.indexOf(id) * 90}ms`
}
</script>

<template>
  <div class="rc-home relative w-full flex flex-1 flex-col overflow-hidden">
    <div class="rc-home-grid pointer-events-none absolute inset-x-0 top-0 h-[900px] -z-10" aria-hidden="true" />

    <!-- Hero -->
    <section class="mx-auto max-w-[1200px] w-full grid grid-cols-1 items-center gap-10 px-6 pb-16 pt-12 lg:grid-cols-[minmax(0,1.2fr)_minmax(0,1fr)] lg:gap-0 md:pb-24 md:pt-20">
      <div class="rc-rise flex flex-col items-start gap-6">
        <span class="rc-home-kicker inline-flex items-center gap-2 rounded-full px-3 py-1 text-xs text-muted-foreground font-mono tracking-wide backdrop-blur">
          <span class="rc-home-dot" aria-hidden="true" />
          {{ hero.kicker }}
        </span>
        <h1 class="text-[2.5rem] font-bold leading-[1.04] tracking-[-0.035em] sm:text-6xl xl:text-[3.9rem]">
          {{ hero.title }}
          <span class="rc-home-accent block">{{ hero.accent }}</span>
        </h1>
        <p class="max-w-[30rem] text-pretty text-lg text-muted-foreground leading-relaxed">
          {{ hero.tagline }}
        </p>
        <div class="flex flex-wrap items-center gap-3">
          <a
            v-for="button of buttons"
            :key="button.text"
            :href="button.link"
            :target="button.target"
            :rel="button.target ? 'noreferrer' : undefined"
            :class="button.primary ? 'rc-home-cta' : 'rc-home-button'"
            class="group inline-flex items-center gap-2 rounded-xl px-5 py-3 text-sm font-semibold transition duration-200"
          >
            <span v-if="button.link?.includes('github.com')" class="i-lucide-github text-base" aria-hidden="true" />
            {{ button.text }}
            <span v-if="button.primary" class="i-lucide-arrow-right text-base transition-transform duration-200 group-hover:translate-x-0.5" aria-hidden="true" />
          </a>
        </div>
        <button
          v-if="hero.install"
          type="button"
          class="rc-home-install group max-w-full inline-flex items-center gap-3 rounded-xl py-2.5 pl-4 pr-3 text-left text-sm font-mono backdrop-blur"
          :aria-label="`Copy: ${hero.install}`"
          @click="copy(hero.install)"
        >
          <span class="select-none text-muted-foreground/70" aria-hidden="true">$</span>
          <span class="truncate">{{ hero.install }}</span>
          <span
            :class="copied === hero.install ? 'i-lucide-check text-[hsl(var(--rc-accent-text))]' : 'i-lucide-copy text-muted-foreground'"
            class="flex-none text-base"
            aria-hidden="true"
          />
        </button>
      </div>

      <div class="rc-home-figure relative min-w-0">
        <div class="rc-home-glow pointer-events-none absolute inset-0 -z-1" aria-hidden="true" />
        <div class="rc-home-stage relative w-full lg:ml-[-6%] lg:w-[118%]" :style="stageStyle">
          <svg
            class="absolute inset-0 h-full w-full overflow-visible"
            :viewBox="`${viewBox.x} ${viewBox.y} ${viewBox.w} ${viewBox.h}`"
            role="img"
            :aria-label="hero.figureLabel"
          >
            <template v-for="shape of shapes" :key="shape.id">
              <g class="rc-block" :class="[`tone-${shape.tone}`, { 'rc-float': shape.id === 'agent' }]" :style="{ animationDelay: delay(shape.id) }">
                <polygon class="face-left" :points="shape.left" />
                <polygon class="face-right" :points="shape.right" />
                <polygon class="face-top" :points="shape.top" />
                <polyline v-for="(seam, i) of shape.seams" :key="i" class="seam" :points="seam" />
              </g>
              <polyline v-if="shape.id === 'workspace'" class="rc-tether" :points="tether" :style="{ animationDelay: delay('agent') }" />
              <g v-if="shape.id === 'plate'" class="rc-plate-marks">
                <polyline v-for="(line, i) of gridLines" :key="`g${i}`" class="grid" :points="line" />
                <polyline v-for="(path, i) of conveyorPaths" :key="`c${i}`" class="conveyor" :points="path" />
              </g>
            </template>
          </svg>

          <span
            v-for="decal of decals"
            :key="decal.id"
            class="rc-decal"
            :class="[`tone-${decal.tone}`, { 'rc-float': decal.id === 'agent' }]"
            :style="{ ...decal.style, animationDelay: delay(decal.id) }"
            aria-hidden="true"
          >
            <span :class="decal.icon" />
          </span>

          <span
            v-for="tag of tags"
            :key="tag.id"
            class="rc-tag"
            :class="[`side-${tag.side}`, { 'is-accent': tag.id === 'workspace' }]"
            :style="{ ...tag.style, animationDelay: delay(tag.id) }"
            aria-hidden="true"
          >{{ labels[tag.id] }}</span>
        </div>
      </div>
    </section>

    <!-- Features -->
    <section class="mx-auto max-w-[1200px] w-full px-6 pb-20 md:pb-28">
      <h2 class="mb-8 text-balance text-3xl font-bold tracking-tight md:mb-10 md:text-4xl">
        {{ frontmatter.featuresTitle }}
      </h2>
      <div class="grid gap-3 lg:grid-cols-3 sm:grid-cols-2 sm:gap-4">
        <a
          v-for="feature of features"
          :key="feature.title"
          :href="href(feature.link)"
          class="rc-home-card group flex flex-row items-start gap-4 rounded-2xl p-4 sm:flex-col sm:p-6"
        >
          <span class="rc-home-icon flex-none" aria-hidden="true">
            <span :class="feature.icon" />
          </span>
          <span class="flex flex-col gap-1.5">
            <span class="text-base text-foreground font-semibold">{{ feature.title }}</span>
            <span class="text-sm text-muted-foreground leading-relaxed">{{ feature.details }}</span>
          </span>
        </a>
      </div>
    </section>

    <!-- Quick start -->
    <section class="mx-auto max-w-[1200px] w-full grid items-center gap-8 px-6 pb-20 lg:grid-cols-[minmax(0,2fr)_minmax(0,3fr)] md:pb-28 lg:gap-14">
      <div class="flex flex-col items-start gap-4">
        <h2 class="text-balance text-3xl font-bold tracking-tight md:text-4xl">
          {{ quickstart.title }}
        </h2>
        <p class="max-w-[26rem] text-muted-foreground">
          {{ quickstart.lead }}
        </p>
        <a v-if="quickstart.link" :href="href(quickstart.link.link)" class="rc-home-more group inline-flex items-center gap-1.5 text-sm font-semibold">
          {{ quickstart.link.text }}
          <span class="i-lucide-arrow-right transition-transform duration-200 group-hover:translate-x-0.5" aria-hidden="true" />
        </a>
      </div>
      <div class="rc-home-terminal min-w-0 overflow-hidden rounded-2xl">
        <div class="flex items-center gap-2 border-b border-border/70 px-4 py-3">
          <span class="h-2.5 w-2.5 rounded-full bg-muted-foreground/25" />
          <span class="h-2.5 w-2.5 rounded-full bg-muted-foreground/25" />
          <span class="h-2.5 w-2.5 rounded-full bg-muted-foreground/25" />
          <span class="ml-2 text-xs text-muted-foreground font-mono">~/rc</span>
        </div>
        <ol class="flex flex-col py-3 text-[0.8125rem] font-mono">
          <li v-for="(step, index) of steps" :key="step.command" class="group relative flex items-start gap-3 px-4 py-1.5">
            <span class="w-4 flex-none select-none text-right text-muted-foreground/50 tabular-nums">{{ index + 1 }}</span>
            <span class="min-w-0 flex flex-1 flex-col">
              <span class="text-xs text-muted-foreground/80"># {{ step.label }}</span>
              <code class="rc-home-command overflow-x-auto whitespace-nowrap pb-0.5"><span class="select-none text-[hsl(var(--rc-accent-text))]">$ </span>{{ step.command }}</code>
            </span>
            <button
              type="button"
              class="rc-home-copy flex-none rounded-md p-1.5 text-muted-foreground transition-opacity duration-150"
              :aria-label="`Copy: ${step.command}`"
              @click="copy(step.command)"
            >
              <span :class="copied === step.command ? 'i-lucide-check' : 'i-lucide-copy'" class="block text-sm" aria-hidden="true" />
            </button>
          </li>
        </ol>
      </div>
    </section>

    <!-- Connect -->
    <section class="mx-auto max-w-[1200px] w-full px-6 pb-24 md:pb-32">
      <h2 class="mb-8 text-balance text-3xl font-bold tracking-tight md:mb-10 md:text-4xl">
        {{ frontmatter.connectTitle }}
      </h2>
      <div class="grid gap-4 lg:grid-cols-4 sm:grid-cols-2">
        <a
          v-for="item of connect"
          :key="item.title"
          :href="href(item.link)"
          class="rc-home-card group flex flex-col gap-4 rounded-2xl p-5"
        >
          <span class="flex items-center justify-between">
            <span class="rc-home-icon" aria-hidden="true">
              <span :class="item.icon" />
            </span>
            <span v-if="item.badge" class="rc-home-badge rounded-full px-2 py-0.5 text-[0.6875rem] text-muted-foreground font-mono">{{ item.badge }}</span>
          </span>
          <span class="flex flex-col gap-1">
            <span class="text-foreground font-semibold">{{ item.title }}</span>
            <span class="text-sm text-muted-foreground leading-relaxed">{{ item.details }}</span>
          </span>
        </a>
      </div>
    </section>

    <!-- Footer -->
    <footer class="border-t border-border">
      <div class="mx-auto max-w-[1200px] w-full flex flex-col gap-8 px-6 py-10 md:flex-row md:items-start md:justify-between">
        <div class="flex flex-col gap-3">
          <img :src="withBase('/rc-light.svg')" alt="rc" class="h-6 w-auto self-start dark:hidden">
          <img :src="withBase('/rc.svg')" alt="rc" class="hidden h-6 w-auto self-start dark:block">
          <p class="max-w-[20rem] text-sm text-muted-foreground">
            {{ footer.tagline }}
          </p>
        </div>
        <nav class="flex flex-wrap gap-x-8 gap-y-3 text-sm" :aria-label="footer.navLabel">
          <a
            v-for="link of footerLinks"
            :key="link.text"
            :href="href(link.link)"
            :target="isExternal(link.link) ? '_blank' : undefined"
            :rel="isExternal(link.link) ? 'noreferrer' : undefined"
            class="text-muted-foreground transition-colors duration-150 hover:text-foreground"
          >{{ link.text }}</a>
        </nav>
      </div>
      <div class="mx-auto max-w-[1200px] w-full border-t border-border/60 px-6 py-5 text-xs text-muted-foreground">
        {{ footer.license }}
        <a href="https://github.com/moeru-ai/airi-docs/tree/main/packages/vitepress-theme" class="underline decoration-border underline-offset-4 hover:text-foreground" target="_blank" rel="noreferrer">{{ footer.theme }}</a>
      </div>
    </footer>
  </div>
</template>

<style scoped>
.rc-home {
  --rc-face-top: 0 0% 100%;
  --rc-face-left: 240 5% 95%;
  --rc-face-right: 240 5% 89%;
  --rc-face-stroke: 240 5% 80%;
  --rc-plate-top: 240 5% 97%;
  --rc-plate-side: 240 5% 91%;
  --rc-accent-left: 262 75% 50%;
  --rc-accent-right: 263 70% 40%;
}

.dark .rc-home {
  --rc-face-top: 240 4% 18%;
  --rc-face-left: 240 4% 12%;
  --rc-face-right: 240 5% 9%;
  --rc-face-stroke: 240 4% 26%;
  --rc-plate-top: 240 5% 9%;
  --rc-plate-side: 240 5% 6%;
  --rc-accent-left: 262 70% 52%;
  --rc-accent-right: 263 65% 38%;
}

.rc-home-grid {
  background-image:
    linear-gradient(to right, hsl(var(--rc-grid) / 0.055) 1px, transparent 1px),
    linear-gradient(to bottom, hsl(var(--rc-grid) / 0.055) 1px, transparent 1px);
  background-size: 44px 44px;
  mask-image: radial-gradient(ellipse 75% 60% at 60% 25%, black 25%, transparent 75%);
}

.rc-home-dot {
  width: 0.4375rem;
  height: 0.4375rem;
  border-radius: 999px;
  background: hsl(var(--rc-accent));
  outline: 3px solid hsl(var(--rc-accent) / 0.18);
}

.rc-home-accent {
  color: hsl(var(--rc-accent-text));
}

.rc-home-cta {
  background: hsl(var(--rc-accent));
  color: hsl(var(--rc-accent-foreground));
}

.rc-home-cta:hover {
  background: hsl(var(--rc-accent) / 0.9);
}

/*
 * No 1px borders on the landing page: buttons, cards, the install line, and the terminal
 * sit on `--rc-home-surface`, a soft tint off the page colour (as in `Card.vue`), and turn
 * to an accent tint on hover.
 */
.rc-home {
  --rc-home-surface: hsl(var(--secondary) / 0.85);
}

.dark .rc-home {
  --rc-home-surface: hsl(var(--secondary) / 0.55);
}

.rc-home-kicker {
  background: var(--rc-home-surface);
  backdrop-filter: blur(6px);
}

.rc-home-button {
  background: var(--rc-home-surface);
  color: hsl(var(--foreground));
}

.rc-home-button:hover {
  background: hsl(var(--rc-accent) / 0.12);
}

.rc-home-install {
  background: var(--rc-home-surface);
}

.rc-home-install:hover {
  background: hsl(var(--rc-accent) / 0.1);
}

.rc-home-badge {
  background: hsl(var(--background) / 0.8);
}

.rc-home-more {
  color: hsl(var(--foreground));
}

.rc-home-more:hover {
  color: hsl(var(--rc-accent-text));
}

.rc-home-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 2.5rem;
  height: 2.5rem;
  border-radius: 0.75rem;
  background: hsl(var(--background) / 0.8);
  font-size: 1.25rem;
  color: hsl(var(--foreground) / 0.85);
  transition: color 0.2s ease, background-color 0.2s ease;
}

.rc-home-card {
  background: var(--rc-home-surface);
  transition: background-color 0.2s ease, var(--rc-outline-transition);
}

.rc-home-card:hover {
  background: hsl(var(--rc-accent) / 0.08);
}

.rc-home-card:hover .rc-home-icon {
  background: hsl(var(--rc-accent) / 0.14);
  color: hsl(var(--rc-accent-text));
}

.rc-home-terminal {
  background: var(--rc-home-surface);
}

.rc-home-command {
  /* Long commands scroll; the fade shows there is more. */
  mask-image: linear-gradient(to right, black calc(100% - 2.5rem), transparent);
}

.rc-home-copy {
  opacity: 0;
}

.rc-home-copy:hover {
  background: hsl(var(--secondary));
  color: hsl(var(--foreground));
}

li:hover > .rc-home-copy,
.rc-home-copy:focus-visible {
  opacity: 1;
}

@media (hover: none) {
  .rc-home-copy {
    opacity: 1;
  }
}

/* Illustration */
.rc-home-stage {
  container-type: inline-size;
}

.rc-home-glow {
  background: radial-gradient(ellipse 55% 50% at 62% 58%, hsl(var(--rc-accent) / 0.16), transparent 70%);
  filter: blur(8px);
}

.rc-block polygon {
  stroke: hsl(var(--rc-face-stroke));
  stroke-width: 1;
  stroke-linejoin: round;
}

.rc-block .face-top {
  fill: hsl(var(--rc-face-top));
}

.rc-block .face-left {
  fill: hsl(var(--rc-face-left));
}

.rc-block .face-right {
  fill: hsl(var(--rc-face-right));
}

.tone-plate .face-top {
  fill: hsl(var(--rc-plate-top));
}

.tone-plate .face-left,
.tone-plate .face-right {
  fill: hsl(var(--rc-plate-side));
}

.tone-env .face-top {
  fill: hsl(var(--rc-face-left));
}

.seam {
  fill: none;
  stroke: hsl(var(--rc-face-stroke));
  stroke-width: 1;
}

.tone-accent polygon {
  stroke: hsl(var(--rc-accent-right));
}

.tone-accent .face-top {
  fill: hsl(var(--rc-accent));
}

.tone-accent .face-left {
  fill: hsl(var(--rc-accent-left));
}

.tone-accent .face-right {
  fill: hsl(var(--rc-accent-right));
}

.rc-plate-marks .grid {
  fill: none;
  stroke: hsl(var(--rc-face-stroke) / 0.45);
  stroke-width: 0.75;
}

.rc-tether {
  fill: none;
  stroke: hsl(var(--rc-accent));
  stroke-width: 1.5;
  stroke-dasharray: 2 4;
  animation: rc-fade 0.6s ease-out both, rc-flow 1.4s linear infinite;
}

.rc-plate-marks .conveyor {
  fill: none;
  stroke: hsl(var(--rc-accent));
  stroke-width: 2.25;
  stroke-linecap: round;
  stroke-linejoin: round;
  stroke-dasharray: 2 7;
  animation: rc-flow 1.4s linear infinite;
}

.rc-decal {
  position: absolute;
  display: block;
  width: var(--decal);
  height: var(--decal);
  /* Lay the icon flat on the top face: x runs right and down, y runs left and down (2:1). */
  transform: translate(-50%, -50%) matrix(0.94, 0.47, -0.94, 0.47, 0, 0);
  color: hsl(var(--foreground) / 0.75);
}

.rc-decal > span {
  display: block;
  width: 100%;
  height: 100%;
}

.rc-decal.tone-accent {
  color: hsl(var(--rc-accent-foreground));
}

.rc-tag {
  position: absolute;
  padding: 0.2em 0.6em;
  border-radius: 999px;
  background: hsl(var(--background) / 0.85);
  color: hsl(var(--muted-foreground));
  font-family: 'DM Mono', ui-monospace, monospace;
  font-size: clamp(0.625rem, 2.3cqw, 0.78rem);
  line-height: 1.4;
  white-space: nowrap;
  backdrop-filter: blur(4px);
}

.rc-tag.is-accent {
  background: hsl(var(--rc-accent) / 0.14);
  color: hsl(var(--rc-accent-text));
}

.rc-tag.side-up {
  transform: translate(-50%, calc(-100% - 0.6em));
}

.rc-tag.side-down {
  transform: translate(-50%, 0.6em);
}

.rc-tag.side-left {
  transform: translate(calc(-100% - 0.8em), -50%);
}

.rc-tag.side-right {
  transform: translate(0.8em, -50%);
}

/* Motion: blocks drop onto the plate one after another, the agent hovers, conveyors run. */
.rc-block,
.rc-decal,
.rc-tag {
  animation: rc-drop 0.7s cubic-bezier(0.16, 1, 0.3, 1) both;
}

.rc-block.rc-float {
  animation:
    rc-drop 0.7s cubic-bezier(0.16, 1, 0.3, 1) both,
    rc-hover 3.2s ease-in-out 0.9s infinite;
}

.rc-decal.rc-float {
  animation:
    rc-drop-decal 0.7s cubic-bezier(0.16, 1, 0.3, 1) both,
    rc-hover-decal 3.2s ease-in-out 0.9s infinite;
}

.rc-decal {
  animation-name: rc-drop-decal;
}

.rc-tag {
  animation-name: rc-fade;
  animation-duration: 0.6s;
}

.rc-rise {
  animation: rc-fade 0.6s ease-out both;
}

@keyframes rc-drop {
  from {
    opacity: 0;
    transform: translateY(-28px);
  }
  to {
    opacity: 1;
    transform: translateY(0);
  }
}

@keyframes rc-drop-decal {
  from {
    opacity: 0;
    transform: translate(-50%, calc(-50% - var(--rc-drop))) matrix(0.94, 0.47, -0.94, 0.47, 0, 0);
  }
  to {
    opacity: 1;
    transform: translate(-50%, -50%) matrix(0.94, 0.47, -0.94, 0.47, 0, 0);
  }
}

@keyframes rc-hover {
  0%,
  100% {
    transform: translateY(0);
  }
  50% {
    transform: translateY(-7px);
  }
}

@keyframes rc-hover-decal {
  0%,
  100% {
    transform: translate(-50%, -50%) matrix(0.94, 0.47, -0.94, 0.47, 0, 0);
  }
  50% {
    transform: translate(-50%, calc(-50% - var(--rc-hover))) matrix(0.94, 0.47, -0.94, 0.47, 0, 0);
  }
}

@keyframes rc-fade {
  from {
    opacity: 0;
  }
  to {
    opacity: 1;
  }
}

@keyframes rc-flow {
  to {
    stroke-dashoffset: -18;
  }
}

@media (prefers-reduced-motion: reduce) {
  .rc-block,
  .rc-block.rc-float,
  .rc-decal,
  .rc-decal.rc-float,
  .rc-tag,
  .rc-rise,
  .rc-tether {
  fill: none;
  stroke: hsl(var(--rc-accent));
  stroke-width: 1.5;
  stroke-dasharray: 2 4;
  animation: rc-fade 0.6s ease-out both, rc-flow 1.4s linear infinite;
}

.rc-plate-marks .conveyor {
    animation: none;
  }
}
</style>
