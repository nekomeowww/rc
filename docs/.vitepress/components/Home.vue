<script setup lang="ts">
import type { ChapterId, EntityKind, FloorStats } from './home/factory/layout'
import type { Factory, HoverInfo } from './home/factory/scene'

import { useEventListener, useIntersectionObserver, useLocalStorage, useMediaQuery, useResizeObserver } from '@vueuse/core'
import { useData, withBase } from 'vitepress'
import { computed, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'

import { useCopyFeedback } from '../composables/use-copy-feedback'
import { agents, chapterAt, chapters as chapterOrder, kindsOf, runtimes } from './home/factory/layout'

type StoryChapterId = Exclude<ChapterId, 'hero'>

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

interface Chapter {
  id: StoryChapterId
  kicker: string
  title: string
  body: string
  command?: string
  link?: FooterLink
  /** Colour key shown under the text: the runtimes or the agents on the floor. */
  legend?: 'runtimes' | 'agents'
}

interface Thing {
  title: string
  body: string
}

/**
 * An icon that stands for a chapter in its text panel. A monochrome dark logo sets `invert`
 * so it stays visible in the dark theme.
 */
interface Mark {
  /** An icon class, or a logo image under `content/public` (see `logos/runtimes/SOURCES.md`). */
  icon?: string
  image?: string
  invert?: boolean
}

/* Page content, from the frontmatter. */

const { theme, frontmatter, isDark } = useData()
const { t } = useI18n()
const { copy, isCopied } = useCopyFeedback()

const hero = computed(() => frontmatter.value.hero ?? {})
const buttons = computed(() => theme.value.homepage?.buttons ?? [])
const features = computed<LinkCard[]>(() => frontmatter.value.features ?? [])
const quickstart = computed(() => frontmatter.value.quickstart ?? {})
const steps = computed<Step[]>(() => quickstart.value.steps ?? [])
const connect = computed<LinkCard[]>(() => frontmatter.value.connect ?? [])
const footer = computed(() => frontmatter.value.footer ?? {})
const footerLinks = computed<FooterLink[]>(() => footer.value.links ?? [])
const story = computed(() => frontmatter.value.story ?? {})
const chapters = computed<Chapter[]>(() => story.value.chapters ?? [])
const things = computed<Partial<Record<EntityKind, Thing>>>(() => story.value.things ?? {})
const statLabels = computed<Partial<Record<keyof FloorStats, string>>>(() => story.value.stats ?? {})

function isExternal(link: string) {
  return /^https?:/.test(link)
}

function href(link: string) {
  return isExternal(link) ? link : withBase(link)
}

// The theme keeps its own reduce-motion switch next to the system setting.
const systemReducedMotion = useMediaQuery('(prefers-reduced-motion: reduce)')
const themeReducedMotion = useLocalStorage('docs:settings/reduce-motion', false)
const still = computed(() => systemReducedMotion.value || themeReducedMotion.value)
const wide = useMediaQuery('(min-width: 1024px)')

/*
 * The scroll story: a sticky stage under the theme's header shows the factory floor, and one
 * viewport-tall block per chapter scrolls over it. Scroll progress across the whole story
 * drives the camera (`layout.ts`), so chapter k is in focus when its block fills the stage.
 */

// NOTICE: the height of the theme's header; the template's `68px` classes repeat it.
const headerHeight = 68

const storyEl = ref<HTMLElement>()
const progress = ref(0)
const active = computed(() => chapterAt(progress.value))
const storyHeight = computed(() => `calc(${chapterOrder.length} * (100svh - ${headerHeight}px))`)

const railChapters = computed(() => [
  { id: 'hero' as ChapterId, name: hero.value.kicker ?? '' },
  ...chapters.value.map(c => ({ id: c.id as ChapterId, name: kickerName(c.kicker) })),
])

function stageHeight() {
  return window.innerHeight - headerHeight
}

function measure() {
  const el = storyEl.value
  if (!el)
    return
  const rect = el.getBoundingClientRect()
  progress.value = Math.min(1, Math.max(0, (headerHeight - rect.top) / Math.max(rect.height - stageHeight(), 1)))
  factory.value?.setProgress(progress.value)
}

/** Scrolls to the point where chapter `index` is in focus, the same mapping `measure` reads. */
function goToChapter(index: number) {
  const el = storyEl.value
  if (!el)
    return
  const top = el.getBoundingClientRect().top + window.scrollY
  const range = el.offsetHeight - stageHeight()
  window.scrollTo({ top: top - headerHeight + range * (index / (chapterOrder.length - 1)), behavior: still.value ? 'auto' : 'smooth' })
}

function chapterClasses(id: ChapterId) {
  // A small screen stacks the panel over the scene, so a dimmed neighbour would show through it.
  return active.value === id ? 'opacity-100 translate-y-0' : 'opacity-0 translate-y-3 lg:opacity-20'
}

/* The factory floor: the three.js scene on the stage, its labels, hover card, and stats. */

const canvasEl = ref<HTMLCanvasElement>()
const labelLayer = ref<HTMLElement>()
const factory = shallowRef<Factory | null>(null)
const webgl = ref(true)
const stats = ref<FloorStats>()
const hover = shallowRef<{ info: HoverInfo, x: number, y: number } | null>(null)
const hoverThing = computed(() => (hover.value ? things.value[hover.value.info.kind] : undefined))
const highlightedKind = ref<EntityKind | null>(null)

let disposed = false

onMounted(async () => {
  // three.js only loads in the browser, after the page is interactive.
  const { createFactory } = await import('./home/factory/scene')
  if (disposed || !canvasEl.value || !labelLayer.value)
    return
  factory.value = createFactory(canvasEl.value, {
    dark: isDark.value,
    still: still.value,
    labelLayer: labelLayer.value,
    focusShift: () => (wide.value ? { x: 0.2, y: 0 } : { x: 0, y: 0.2 }),
    onStats: (s) => {
      stats.value = s
    },
    onHover: (info, x, y) => {
      if (!info && !hover.value)
        return
      hover.value = info ? { info, x, y } : null
    },
  })
  webgl.value = factory.value !== null
  measure()
  if (!still.value)
    factory.value?.start()
})

onBeforeUnmount(() => {
  disposed = true
  factory.value?.dispose()
})

watch(isDark, dark => factory.value?.setDark(dark))
useEventListener('scroll', measure, { passive: true })
useResizeObserver(canvasEl, () => factory.value?.resize())
useIntersectionObserver(storyEl, ([entry]) => {
  if (still.value)
    return
  if (entry?.isIntersecting)
    factory.value?.start()
  else
    factory.value?.stop()
})

function highlight(kind: EntityKind | null) {
  highlightedKind.value = kind
  factory.value?.highlight(kind ? [kind] : null)
}

/* Chapter panels. */

/** The name of a chapter, from its kicker (`01 · Repository`); its icons stand in for the number. */
function kickerName(kicker: string) {
  const [first, ...rest] = kicker.split('·').map(part => part.trim())
  return rest.length ? rest.join(' · ') : first
}

/** The things each chapter builds, for the chips that point them out on the floor. */
const floorThings = computed(() => Object.fromEntries(chapters.value.map(chapter => [
  chapter.id,
  kindsOf(chapter.id).flatMap((kind) => {
    const thing = things.value[kind]
    return thing ? [{ kind, title: thing.title }] : []
  }),
])) as Partial<Record<StoryChapterId, { kind: EntityKind, title: string }[]>>)

const legends = {
  runtimes: Object.values(runtimes),
  agents: Object.values(agents),
}

/*
 * Icons that stand for each chapter in its text panel: the Git hosts a Repository mirrors, the
 * toolchains an Environment builds, the operating systems Workspaces run, and so on.
 */
const chapterMarks: Record<StoryChapterId, Mark[]> = {
  repository: [
    { icon: 'i-devicon-github', invert: true },
    { icon: 'i-devicon-gitlab' },
    { icon: 'i-devicon-bitbucket' },
  ],
  worktree: [
    { icon: 'i-mingcute-git-branch-line' },
  ],
  environment: [
    { icon: 'i-devicon-go' },
    { icon: 'i-devicon-nodejs' },
    { icon: 'i-devicon-python' },
    { icon: 'i-devicon-rust', invert: true },
    { icon: 'i-devicon-typescript' },
  ],
  workspace: [
    { image: '/logos/runtimes/runc.svg' },
    { image: '/logos/runtimes/gvisor.png' },
    { image: '/logos/runtimes/kata-containers.png' },
    { icon: 'i-devicon-windows11' },
  ],
  agent: [
    { icon: 'i-lobe-icons-claudecode-color' },
    { icon: 'i-lobe-icons-codex-color' },
    { icon: 'i-lobe-icons-geminicli-color' },
    { icon: 'i-lobe-icons-opencode' },
  ],
  device: [
    { icon: 'i-devicon-xcode' },
    { icon: 'i-devicon-swift' },
  ],
  features: [
    { icon: 'i-devicon-docker' },
    { icon: 'i-lobe-icons-nvidia-color' },
    { icon: 'i-devicon-linux' },
  ],
  gateway: [
    { icon: 'i-mingcute-terminal-box-line' },
    { icon: 'i-mingcute-safe-lock-line' },
    { icon: 'i-mingcute-code-line' },
  ],
  field: [
    { icon: 'i-devicon-kubernetes' },
  ],
}

/* Static classes shared by several elements. */

const statKeys = [
  'repositories',
  'worktrees',
  'workspaces',
  'agents',
] as const

const paletteClasses = [
  '[--rc-home-surface:hsl(var(--secondary)/0.85)]',
  'dark:[--rc-home-surface:hsl(var(--secondary)/0.55)]',
]

const cardClasses = [
  // `rc-home-card` stays for the hover outline in `theme/rc.css`.
  'rc-home-card',
  'group/home-card',
  'bg-[var(--rc-home-surface)]',
  '[transition:background-color_0.2s_ease,var(--rc-outline-transition)]',
  'hover:bg-[hsl(var(--rc-accent)/0.08)]',
]

const iconClasses = [
  'inline-flex',
  'items-center',
  'justify-center',
  'w-10',
  'h-10',
  'rounded-xl',
  'bg-background/80',
  'text-[1.25rem]',
  'text-foreground/85',
  '[transition:color_0.2s_ease,background-color_0.2s_ease]',
  'group-hover/home-card:bg-[hsl(var(--rc-accent)/0.14)]',
  'group-hover/home-card:text-[hsl(var(--rc-accent-text))]',
]
</script>

<template>
  <!-- The landing page reads in the docs' body font; only the theme's nav keeps the rounded one. -->
  <div class="relative w-full flex flex-1 flex-col overflow-x-clip font-sans" :class="paletteClasses">
    <!-- Hero and the scroll story over the factory floor -->
    <section ref="storyEl" class="relative" :style="{ height: storyHeight }">
      <div class="sticky top-[68px] h-[calc(100svh-68px)] overflow-hidden" role="img" :aria-label="hero.figureLabel">
        <div
          v-if="!webgl"
          class="absolute inset-0 [background:radial-gradient(ellipse_55%_50%_at_62%_50%,hsl(var(--rc-accent)/0.14),transparent_70%)]"
          aria-hidden="true"
        />
        <canvas ref="canvasEl" class="rc-factory absolute inset-0 h-full w-full" aria-hidden="true" />
        <div class="rc-factory-blur pointer-events-none absolute inset-0" aria-hidden="true" />
        <!-- Open text on large screens reads over a soft wash instead of a card. -->
        <div
          class="pointer-events-none absolute inset-y-0 left-0 hidden w-[56%] lg:block [background:linear-gradient(90deg,hsl(var(--background))_0%,hsl(var(--background)/0.88)_38%,hsl(var(--background)/0.5)_62%,transparent)]"
          aria-hidden="true"
        />
        <div ref="labelLayer" class="pointer-events-none absolute inset-0" aria-hidden="true" />
        <div
          v-if="hover && hoverThing"
          :class="[
            'pointer-events-none',
            'absolute',
            'z-10',
            'w-64',
            'flex',
            'flex-col',
            'gap-1',
            'rounded-xl',
            'bg-background/95',
            'px-4',
            'py-3',
            'text-sm',
            'shadow-[0_12px_32px_hsl(240_6%_5%/0.18)]',
            'backdrop-blur',
          ]"
          :style="{ left: `${hover.x + 18}px`, top: `${hover.y + 18}px` }"
          aria-hidden="true"
        >
          <span class="text-foreground font-semibold">{{ hoverThing.title }}<span v-if="hover.info.label" class="ml-2 text-xs text-muted-foreground font-normal">{{ hover.info.label }}</span></span>
          <span class="text-muted-foreground leading-relaxed">{{ hoverThing.body }}</span>
        </div>
        <nav
          v-if="webgl"
          class="pointer-events-none absolute right-4 top-1/2 hidden -translate-y-1/2 lg:block"
          :aria-label="t('rc.home.chapters')"
        >
          <ol class="m-0 flex flex-col list-none items-end gap-1 p-0">
            <li v-for="(item, index) of railChapters" :key="item.id">
              <button
                type="button"
                class="group/rail relative pointer-events-auto flex items-center py-1.5 pl-2 text-xs"
                :aria-current="active === item.id ? 'step' : undefined"
                @click="goToChapter(index)"
              >
                <span
                  class="pointer-events-none absolute right-full mr-2 whitespace-nowrap rounded-full bg-background/85 px-2 py-0.5 text-foreground opacity-0 backdrop-blur transition-opacity duration-300 group-hover/rail:opacity-100 group-focus-visible/rail:opacity-100"
                >{{ index === 0 ? 'rc' : item.name }}</span>
                <span
                  class="h-[3px] rounded-full transition-all duration-300"
                  :class="active === item.id ? 'w-8 bg-[hsl(var(--rc-accent))]' : 'w-3 bg-muted-foreground/35 group-hover/rail:w-5'"
                  aria-hidden="true"
                />
              </button>
            </li>
          </ol>
        </nav>
        <dl
          v-if="stats && webgl"
          :class="[
            'absolute',
            'bottom-6',
            'right-6',
            'hidden',
            'lg:grid',
            'grid-cols-[auto_auto]',
            'gap-x-6',
            'gap-y-1',
            'rounded-xl',
            'bg-background/80',
            'px-4',
            'py-3',
            'text-xs',
            'tabular-nums',
            'backdrop-blur',
            'transition-opacity',
            'duration-500',
            active === 'hero' ? 'opacity-0' : 'opacity-100',
          ]"
          aria-hidden="true"
        >
          <template v-for="key of statKeys" :key="key">
            <dt :class="key === 'workspaces' ? 'text-[hsl(var(--rc-accent-text))]' : 'text-muted-foreground'">{{ statLabels[key] }}</dt>
            <dd class="m-0 text-right tabular-nums" :class="key === 'workspaces' ? 'text-[hsl(var(--rc-accent-text))]' : ''">{{ stats[key] }}</dd>
          </template>
        </dl>
      </div>

      <div class="pointer-events-none relative mt-[calc(68px-100svh)]">
        <div
          class="mx-auto h-[calc(100svh-68px)] max-w-[1200px] w-full flex items-end px-3 pb-4 transition-opacity duration-500 sm:px-6 sm:pb-10 2xl:max-w-[1560px] min-[2400px]:max-w-[2100px] lg:items-center lg:pb-0"
          :class="chapterClasses('hero')"
        >
          <div class="rc-rise pointer-events-auto min-w-0 w-full max-w-[34rem] flex flex-col items-start gap-4 min-[2400px]:max-w-[46rem] rounded-2xl bg-background/75 p-4 backdrop-blur sm:gap-6 sm:p-5 lg:bg-transparent lg:p-0 lg:backdrop-blur-none">
            <span class="inline-flex items-center rounded-full bg-[var(--rc-home-surface)] px-3 py-1 text-xs text-muted-foreground backdrop-blur-[6px]">
              {{ hero.kicker }}
            </span>
            <h1 class="text-[1.875rem] font-bold leading-[1.08] tracking-[-0.02em] sm:text-6xl xl:text-[3.9rem] min-[2400px]:text-[5.4rem]">
              {{ hero.title }}
              <span class="block text-[hsl(var(--rc-accent-text))]">{{ hero.accent }}</span>
            </h1>
            <p class="max-w-[30rem] text-pretty text-[0.9375rem] text-muted-foreground leading-relaxed sm:text-lg min-[2400px]:max-w-[40rem] min-[2400px]:text-2xl">
              {{ hero.tagline }}
            </p>
            <div class="flex flex-wrap items-center gap-2 sm:gap-3">
              <a
                v-for="button of buttons"
                :key="button.text"
                :href="button.link"
                :target="button.target"
                :rel="button.target ? 'noreferrer' : undefined"
                :class="button.primary
                  ? ['bg-[hsl(var(--rc-accent))]', 'text-[hsl(var(--rc-accent-foreground))]', 'hover:bg-[hsl(var(--rc-accent)/0.9)]']
                  : ['bg-[var(--rc-home-surface)]', 'text-foreground', 'hover:bg-[hsl(var(--rc-accent)/0.12)]']"
                class="group inline-flex items-center gap-1.5 rounded-xl px-3.5 py-2.5 text-[0.8125rem] font-semibold transition duration-200 sm:gap-2 sm:px-5 sm:py-3 sm:text-sm"
              >
                <span v-if="button.link?.includes('github.com')" class="i-lucide-github text-base" aria-hidden="true" />
                <!-- On the narrowest phones the GitHub button keeps only its icon, so the three buttons share one row. -->
                <span :class="button.link?.includes('github.com') ? 'max-[389px]:sr-only' : ''">{{ button.text }}</span>
                <span v-if="button.primary" class="i-lucide-arrow-right text-base transition-transform duration-200 group-hover:translate-x-0.5" aria-hidden="true" />
              </a>
            </div>
            <button
              v-if="hero.install"
              type="button"
              class="group max-w-full inline-flex items-center gap-3 rounded-xl bg-[var(--rc-home-surface)] py-2.5 pl-4 pr-3 text-left text-sm font-mono backdrop-blur hover:bg-[hsl(var(--rc-accent)/0.1)] max-sm:[@media(max-height:720px)]:hidden"
              :aria-label="t('rc.home.copy-command', { command: hero.install })"
              @click="copy(hero.install)"
            >
              <span class="select-none text-muted-foreground/70" aria-hidden="true">$</span>
              <span class="truncate">{{ hero.install }}</span>
              <span
                :class="isCopied(hero.install) ? 'i-lucide-check text-[hsl(var(--rc-accent-text))]' : 'i-lucide-copy text-muted-foreground'"
                class="flex-none text-base"
                aria-hidden="true"
              />
            </button>
          </div>
        </div>

        <div
          v-for="chapter of chapters"
          :key="chapter.id"
          class="mx-auto h-[calc(100svh-68px)] max-w-[1200px] w-full flex items-end px-3 pb-4 sm:px-6 sm:pb-10 2xl:max-w-[1560px] min-[2400px]:max-w-[2100px] lg:items-center lg:pb-0"
        >
          <article
            :class="[
              'pointer-events-auto',
              'min-w-0',
              'w-full',
              'max-w-[26rem]',
              'flex',
              'flex-col',
              'items-start',
              'gap-3',
              'rounded-2xl',
              'bg-background/80',
              'p-5',
              'sm:gap-4',
              'sm:p-6',
              'backdrop-blur',
              'transition-[opacity,transform]',
              'duration-500',
              'lg:max-w-[30rem]',
              'lg:gap-5',
              'lg:rounded-none',
              'lg:bg-transparent',
              'lg:p-0',
              'lg:backdrop-blur-none',
              '2xl:max-w-[34rem]',
              'min-[2400px]:max-w-[54rem]',
              'min-[2400px]:gap-7',
              chapterClasses(chapter.id),
            ]"
          >
            <div class="flex flex-wrap items-center gap-x-4 gap-y-3 lg:flex-col lg:items-start">
              <!-- Bare logos, not tiles: the marks read as the things the chapter is about. -->
              <ul class="m-0 flex list-none items-center gap-3.5 p-0 lg:gap-5 min-[2400px]:gap-7" aria-hidden="true">
                <li
                  v-for="mark of chapterMarks[chapter.id]"
                  :key="mark.icon ?? mark.image"
                  :class="[
                    'flex',
                    'items-center',
                    'justify-center',
                    'text-[1.75rem]',
                    'lg:text-[2.375rem]',
                    'min-[2400px]:text-[3.5rem]',
                    chapterMarks[chapter.id].length === 1 ? 'text-[hsl(var(--rc-accent-text))]' : 'text-foreground',
                  ]"
                >
                  <img v-if="mark.image" :src="withBase(mark.image)" alt="" class="h-[1em] w-[1em] object-contain">
                  <span v-else :class="[mark.icon, mark.invert ? 'dark:invert' : '']" />
                </li>
              </ul>
              <!-- The icons already name the chapter on a small screen, where room is short. -->
              <span class="hidden text-sm text-[hsl(var(--rc-accent-text))] font-medium lg:inline min-[2400px]:text-lg">{{ kickerName(chapter.kicker) }}</span>
            </div>
            <h2 class="text-balance text-2xl font-semibold leading-[1.15] tracking-[-0.01em] md:text-4xl 2xl:text-5xl min-[2400px]:text-7xl">
              {{ chapter.title }}
            </h2>
            <p class="text-pretty text-[0.9375rem] text-muted-foreground leading-relaxed sm:text-base 2xl:text-lg min-[2400px]:text-2xl">
              {{ chapter.body }}
            </p>
            <!-- The legend and the floor chips point at the scene beside the text, so small screens leave them out. -->
            <ul v-if="chapter.legend" class="m-0 hidden flex-wrap list-none gap-2 p-0 lg:flex">
              <li
                v-for="item of legends[chapter.legend]"
                :key="item.label"
                class="inline-flex items-center gap-2 rounded-full bg-[var(--rc-home-surface)] px-3 py-1 text-[0.8125rem] min-[2400px]:text-base"
              >
                <!-- The inset ring keeps a pale swatch such as runc's visible on the pale chip. -->
                <span class="h-2.5 w-2.5 rounded-[3px] ring-1 ring-foreground/20 ring-inset" :style="{ background: item.color }" aria-hidden="true" />
                {{ item.label }}
              </li>
            </ul>
            <ul v-else-if="webgl && floorThings[chapter.id]?.length" class="m-0 hidden flex-wrap list-none gap-2 p-0 lg:flex">
              <li v-for="item of floorThings[chapter.id]" :key="item.kind">
                <button
                  type="button"
                  class="inline-flex items-center gap-2 rounded-full px-3 py-1 text-[0.8125rem] transition-colors duration-200 min-[2400px]:text-base"
                  :class="highlightedKind === item.kind ? 'bg-[hsl(var(--rc-accent)/0.16)] text-[hsl(var(--rc-accent-text))]' : 'bg-[var(--rc-home-surface)] text-foreground'"
                  :aria-pressed="highlightedKind === item.kind"
                  @pointerenter="highlight(item.kind)"
                  @pointerleave="highlight(null)"
                  @focus="highlight(item.kind)"
                  @blur="highlight(null)"
                >
                  <span class="i-lucide-scan-eye text-sm" aria-hidden="true" />
                  {{ item.title }}
                </button>
              </li>
            </ul>
            <button
              v-if="chapter.command"
              type="button"
              class="max-w-full inline-flex items-center gap-3 rounded-xl bg-[var(--rc-home-surface)] py-2 pl-3 pr-2.5 text-left text-xs font-mono backdrop-blur hover:bg-[hsl(var(--rc-accent)/0.1)] min-[2400px]:py-3 min-[2400px]:pl-4 min-[2400px]:text-sm"
              :aria-label="t('rc.home.copy-command', { command: chapter.command })"
              @click="copy(chapter.command)"
            >
              <span class="select-none text-[hsl(var(--rc-accent-text))]" aria-hidden="true">$</span>
              <span class="truncate">{{ chapter.command }}</span>
              <span
                :class="isCopied(chapter.command) ? 'i-lucide-check text-[hsl(var(--rc-accent-text))]' : 'i-lucide-copy text-muted-foreground'"
                class="flex-none text-sm"
                aria-hidden="true"
              />
            </button>
            <a v-if="chapter.link" :href="href(chapter.link.link)" class="group inline-flex items-center gap-1.5 text-sm text-foreground font-semibold hover:text-[hsl(var(--rc-accent-text))] min-[2400px]:text-base">
              {{ chapter.link.text }}
              <span class="i-lucide-arrow-right transition-transform duration-200 group-hover:translate-x-0.5" aria-hidden="true" />
            </a>
          </article>
        </div>
      </div>
    </section>

    <!-- Features -->
    <section class="mx-auto max-w-[1200px] w-full px-6 pb-20 pt-16 md:pb-28 md:pt-24">
      <h2 class="mb-8 text-balance text-3xl font-bold tracking-tight md:mb-10 md:text-4xl">
        {{ frontmatter.featuresTitle }}
      </h2>
      <div class="grid gap-3 lg:grid-cols-3 sm:grid-cols-2 sm:gap-4">
        <a
          v-for="feature of features"
          :key="feature.title"
          :href="href(feature.link)"
          :class="cardClasses"
          class="flex flex-row items-start gap-4 rounded-2xl p-4 sm:flex-col sm:p-6"
        >
          <span :class="iconClasses" class="flex-none" aria-hidden="true">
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
        <a v-if="quickstart.link" :href="href(quickstart.link.link)" class="group inline-flex items-center gap-1.5 text-sm text-foreground font-semibold hover:text-[hsl(var(--rc-accent-text))]">
          {{ quickstart.link.text }}
          <span class="i-lucide-arrow-right transition-transform duration-200 group-hover:translate-x-0.5" aria-hidden="true" />
        </a>
      </div>
      <div class="min-w-0 overflow-hidden rounded-2xl bg-[var(--rc-home-surface)]">
        <div class="flex items-center gap-2 border-b border-border/70 px-4 py-3">
          <span class="h-2.5 w-2.5 rounded-full bg-muted-foreground/25" />
          <span class="h-2.5 w-2.5 rounded-full bg-muted-foreground/25" />
          <span class="h-2.5 w-2.5 rounded-full bg-muted-foreground/25" />
          <span class="ml-2 text-xs text-muted-foreground font-mono">~/rc</span>
        </div>
        <ol class="flex flex-col py-3 text-[0.8125rem] font-mono">
          <li v-for="(step, index) of steps" :key="step.command" class="group/line relative flex items-start gap-3 px-4 py-1.5">
            <span class="w-4 flex-none select-none text-right text-muted-foreground/50 tabular-nums">{{ index + 1 }}</span>
            <span class="min-w-0 flex flex-1 flex-col">
              <span class="text-xs text-muted-foreground/80"># {{ step.label }}</span>
              <!-- Long commands scroll; the fade shows there is more. -->
              <code class="overflow-x-auto whitespace-nowrap pb-0.5 [mask-image:linear-gradient(to_right,black_calc(100%-2.5rem),transparent)]"><span class="select-none text-[hsl(var(--rc-accent-text))]">$ </span>{{ step.command }}</code>
            </span>
            <button
              type="button"
              class="flex-none rounded-md p-1.5 text-muted-foreground transition-opacity duration-150"
              :class="[
                'opacity-0',
                'hover:bg-secondary',
                'hover:text-foreground',
                'group-hover/line:opacity-100',
                'focus-visible:opacity-100',
                '[@media(hover:none)]:opacity-100',
              ]"
              :aria-label="t('rc.home.copy-command', { command: step.command })"
              @click="copy(step.command)"
            >
              <span :class="isCopied(step.command) ? 'i-lucide-check' : 'i-lucide-copy'" class="block text-sm" aria-hidden="true" />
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
          :class="cardClasses"
          class="flex flex-col gap-4 rounded-2xl p-5"
        >
          <span class="flex items-center justify-between">
            <span :class="iconClasses" aria-hidden="true">
              <span :class="item.icon" />
            </span>
            <span v-if="item.badge" class="rounded-full bg-background/80 px-2 py-0.5 text-[0.6875rem] text-muted-foreground font-mono">{{ item.badge }}</span>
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
          <p v-if="footer.tagline" class="max-w-[20rem] text-sm text-muted-foreground">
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
/*
 * The floor fades out toward the edges of the stage: the canvas is masked to an ellipse
 * around the focus, and a blur ring over the stage softens what is left near the edges.
 * The ellipse sits right of center on wide screens, where the text takes the left side.
 */
.rc-factory,
.rc-factory-blur {
  --rc-focus-x: 50%;
  --rc-focus-y: 32%;
}

.rc-factory {
  mask-image: radial-gradient(ellipse 60% 62% at var(--rc-focus-x) var(--rc-focus-y), black 35%, transparent 100%);
}

@media (min-width: 1024px) {
  .rc-factory,
  .rc-factory-blur {
    --rc-focus-x: 64%;
    --rc-focus-y: 50%;
  }

  /* The text column on the left also fades the floor out, so headlines stay readable. */
  .rc-factory {
    mask-image:
      radial-gradient(ellipse 60% 62% at var(--rc-focus-x) var(--rc-focus-y), black 35%, transparent 100%),
      linear-gradient(to right, transparent 24%, black 50%);
    mask-composite: intersect;
  }
}

.rc-factory-blur {
  backdrop-filter: blur(8px);
  mask-image: radial-gradient(ellipse 60% 62% at var(--rc-focus-x) var(--rc-focus-y), transparent 45%, black 90%);
}

/* A full-screen backdrop blur costs GPU time per pixel; on very large viewports the masked edge alone is enough. */
@media (min-width: 2200px) {
  .rc-factory-blur {
    backdrop-filter: none;
  }
}

.rc-rise {
  animation: rc-fade 0.6s ease-out both;
}

@keyframes rc-fade {
  from {
    opacity: 0;
  }
  to {
    opacity: 1;
  }
}

@media (prefers-reduced-motion: reduce) {
  .rc-rise {
    animation: none;
  }
}
</style>
