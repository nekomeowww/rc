<script setup lang="ts">
import type { HeroBlockId, HeroTone, TagSide } from './home/hero-figure'

import { useData, withBase } from 'vitepress'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

import { useCopyFeedback } from '../composables/use-copy-feedback'
import { conveyorPaths, decals, delay, gridLines, shapes, stageStyle, tags, tether, viewBox } from './home/hero-figure'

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
const { t } = useI18n()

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

const { copy, isCopied } = useCopyFeedback()

/*
 * Colours of the page. The illustration's faces take HSL triplets; the surface is a soft
 * tint off the page colour (as in `Card.vue`). No 1px borders on the landing page: buttons,
 * cards, the install line, and the terminal sit on `--rc-home-surface` and turn to an accent
 * tint on hover.
 */
const paletteClasses = [
  '[--rc-face-top:0_0%_100%]',
  '[--rc-face-left:240_5%_95%]',
  '[--rc-face-right:240_5%_89%]',
  '[--rc-face-stroke:240_5%_80%]',
  '[--rc-plate-top:240_5%_97%]',
  '[--rc-plate-side:240_5%_91%]',
  '[--rc-accent-left:262_75%_50%]',
  '[--rc-accent-right:263_70%_40%]',
  '[--rc-home-surface:hsl(var(--secondary)/0.85)]',
  'dark:[--rc-face-top:240_4%_18%]',
  'dark:[--rc-face-left:240_4%_12%]',
  'dark:[--rc-face-right:240_5%_9%]',
  'dark:[--rc-face-stroke:240_4%_26%]',
  'dark:[--rc-plate-top:240_5%_9%]',
  'dark:[--rc-plate-side:240_5%_6%]',
  'dark:[--rc-accent-left:262_70%_52%]',
  'dark:[--rc-accent-right:263_65%_38%]',
  'dark:[--rc-home-surface:hsl(var(--secondary)/0.55)]',
]

/** Fill of each face and the edge colour, by block tone. */
const faceClasses: Record<HeroTone, { top: string, left: string, right: string, stroke: string }> = {
  plate: {
    top: 'fill-[hsl(var(--rc-plate-top))]',
    left: 'fill-[hsl(var(--rc-plate-side))]',
    right: 'fill-[hsl(var(--rc-plate-side))]',
    stroke: 'stroke-[hsl(var(--rc-face-stroke))]',
  },
  block: {
    top: 'fill-[hsl(var(--rc-face-top))]',
    left: 'fill-[hsl(var(--rc-face-left))]',
    right: 'fill-[hsl(var(--rc-face-right))]',
    stroke: 'stroke-[hsl(var(--rc-face-stroke))]',
  },
  env: {
    top: 'fill-[hsl(var(--rc-face-left))]',
    left: 'fill-[hsl(var(--rc-face-left))]',
    right: 'fill-[hsl(var(--rc-face-right))]',
    stroke: 'stroke-[hsl(var(--rc-face-stroke))]',
  },
  accent: {
    top: 'fill-[hsl(var(--rc-accent))]',
    left: 'fill-[hsl(var(--rc-accent-left))]',
    right: 'fill-[hsl(var(--rc-accent-right))]',
    stroke: 'stroke-[hsl(var(--rc-accent-right))]',
  },
}

function faceClass(tone: HeroTone, face: 'top' | 'left' | 'right') {
  return [faceClasses[tone][face], faceClasses[tone].stroke, '[stroke-width:1]', '[stroke-linejoin:round]']
}

const tagSideClasses: Record<TagSide, string> = {
  up: '[transform:translate(-50%,calc(-100%-0.6em))]',
  down: '[transform:translate(-50%,0.6em)]',
  left: '[transform:translate(calc(-100%-0.8em),-50%)]',
  right: '[transform:translate(0.8em,-50%)]',
}

function tagClasses(id: HeroBlockId, side: TagSide) {
  return [
    'rc-tag',
    'absolute',
    'py-[0.2em]',
    'px-[0.6em]',
    'rounded-full',
    '[font-family:DM_Mono,ui-monospace,monospace]',
    'text-[clamp(0.625rem,2.3cqw,0.78rem)]',
    'leading-[1.4]',
    'whitespace-nowrap',
    'backdrop-blur-[4px]',
    tagSideClasses[side],
    ...id === 'workspace'
      ? ['bg-[hsl(var(--rc-accent)/0.14)]', 'text-[hsl(var(--rc-accent-text))]']
      : ['bg-background/85', 'text-muted-foreground'],
  ]
}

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
  <div class="relative w-full flex flex-1 flex-col overflow-hidden" :class="paletteClasses">
    <div
      :class="[
        'pointer-events-none',
        'absolute',
        'inset-x-0',
        'top-0',
        'h-[900px]',
        '-z-10',
        '[background-image:linear-gradient(to_right,hsl(var(--rc-grid)/0.055)_1px,transparent_1px),linear-gradient(to_bottom,hsl(var(--rc-grid)/0.055)_1px,transparent_1px)]',
        '[background-size:44px_44px]',
        '[mask-image:radial-gradient(ellipse_75%_60%_at_60%_25%,black_25%,transparent_75%)]',
      ]"
      aria-hidden="true"
    />

    <!-- Hero -->
    <section class="mx-auto max-w-[1200px] w-full grid grid-cols-1 items-center gap-10 px-6 pb-16 pt-12 lg:grid-cols-[minmax(0,1.2fr)_minmax(0,1fr)] lg:gap-0 md:pb-24 md:pt-20">
      <div class="rc-rise flex flex-col items-start gap-6">
        <span class="inline-flex items-center gap-2 rounded-full bg-[var(--rc-home-surface)] px-3 py-1 text-xs text-muted-foreground font-mono tracking-wide backdrop-blur-[6px]">
          <span
            :class="[
              'w-[0.4375rem]',
              'h-[0.4375rem]',
              'rounded-full',
              'bg-[hsl(var(--rc-accent))]',
              'outline-solid',
              'outline-[3px]',
              'outline-[hsl(var(--rc-accent)/0.18)]',
            ]"
            aria-hidden="true"
          />
          {{ hero.kicker }}
        </span>
        <h1 class="text-[2.5rem] font-bold leading-[1.04] tracking-[-0.035em] sm:text-6xl xl:text-[3.9rem]">
          {{ hero.title }}
          <span class="block text-[hsl(var(--rc-accent-text))]">{{ hero.accent }}</span>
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
            :class="button.primary
              ? ['bg-[hsl(var(--rc-accent))]', 'text-[hsl(var(--rc-accent-foreground))]', 'hover:bg-[hsl(var(--rc-accent)/0.9)]']
              : ['bg-[var(--rc-home-surface)]', 'text-foreground', 'hover:bg-[hsl(var(--rc-accent)/0.12)]']"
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
          class="group max-w-full inline-flex items-center gap-3 rounded-xl bg-[var(--rc-home-surface)] py-2.5 pl-4 pr-3 text-left text-sm font-mono backdrop-blur hover:bg-[hsl(var(--rc-accent)/0.1)]"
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

      <div class="relative min-w-0">
        <div
          :class="[
            'pointer-events-none',
            'absolute',
            'inset-0',
            '-z-1',
            '[background:radial-gradient(ellipse_55%_50%_at_62%_58%,hsl(var(--rc-accent)/0.16),transparent_70%)]',
            '[filter:blur(8px)]',
          ]"
          aria-hidden="true"
        />
        <div class="relative w-full [container-type:inline-size] lg:ml-[-6%] lg:w-[118%]" :style="stageStyle">
          <svg
            class="absolute inset-0 h-full w-full overflow-visible"
            :viewBox="`${viewBox.x} ${viewBox.y} ${viewBox.w} ${viewBox.h}`"
            role="img"
            :aria-label="hero.figureLabel"
          >
            <template v-for="shape of shapes" :key="shape.id">
              <g class="rc-block" :class="{ 'rc-float': shape.id === 'agent' }" :style="{ animationDelay: delay(shape.id) }">
                <polygon :class="faceClass(shape.tone, 'left')" :points="shape.left" />
                <polygon :class="faceClass(shape.tone, 'right')" :points="shape.right" />
                <polygon :class="faceClass(shape.tone, 'top')" :points="shape.top" />
                <polyline
                  v-for="(seam, i) of shape.seams"
                  :key="i"
                  :class="['fill-none', 'stroke-[hsl(var(--rc-face-stroke))]', '[stroke-width:1]']"
                  :points="seam"
                />
              </g>
              <polyline
                v-if="shape.id === 'workspace'"
                :class="[
                  'rc-tether',
                  'fill-none',
                  'stroke-[hsl(var(--rc-accent))]',
                  '[stroke-width:1.5]',
                  '[stroke-dasharray:2_4]',
                ]"
                :points="tether"
                :style="{ animationDelay: delay('agent') }"
              />
              <g v-if="shape.id === 'plate'">
                <polyline
                  v-for="(line, i) of gridLines"
                  :key="`g${i}`"
                  :class="['fill-none', 'stroke-[hsl(var(--rc-face-stroke)/0.45)]', '[stroke-width:0.75]']"
                  :points="line"
                />
                <polyline
                  v-for="(path, i) of conveyorPaths"
                  :key="`c${i}`"
                  :class="[
                    'rc-conveyor',
                    'fill-none',
                    'stroke-[hsl(var(--rc-accent))]',
                    '[stroke-width:2.25]',
                    '[stroke-linecap:round]',
                    '[stroke-linejoin:round]',
                    '[stroke-dasharray:2_7]',
                  ]"
                  :points="path"
                />
              </g>
            </template>
          </svg>

          <span
            v-for="decal of decals"
            :key="decal.id"
            class="rc-decal"
            :class="[
              decal.tone === 'accent' ? 'text-[hsl(var(--rc-accent-foreground))]' : 'text-foreground/75',
              { 'rc-float': decal.id === 'agent' },
            ]"
            :style="{ ...decal.style, animationDelay: delay(decal.id) }"
            aria-hidden="true"
          >
            <span :class="[decal.icon, 'block', 'w-full', 'h-full']" />
          </span>

          <span
            v-for="tag of tags"
            :key="tag.id"
            :class="tagClasses(tag.id, tag.side)"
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
/*
 * Motion stays in CSS: keyframes, several animations on one element, and transforms that
 * the keyframes repeat cannot be expressed as utilities. Blocks drop onto the plate one
 * after another, the agent hovers, conveyors run.
 */
.rc-decal {
  position: absolute;
  display: block;
  width: var(--decal);
  height: var(--decal);
  /* Lay the icon flat on the top face: x runs right and down, y runs left and down (2:1). */
  transform: translate(-50%, -50%) matrix(0.94, 0.47, -0.94, 0.47, 0, 0);
  animation: rc-drop-decal 0.7s cubic-bezier(0.16, 1, 0.3, 1) both;
}

.rc-tether {
  animation: rc-fade 0.6s ease-out both, rc-flow 1.4s linear infinite;
}

.rc-conveyor {
  animation: rc-flow 1.4s linear infinite;
}

.rc-block {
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

.rc-tag {
  animation: rc-fade 0.6s cubic-bezier(0.16, 1, 0.3, 1) both;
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

/*
 * REVIEW: this is how the page renders under reduced motion today, kept as is so the page
 * does not change: every animated piece only fades in, the conveyors stop, but the tether
 * keeps flowing, and the stroke settings on `.rc-block` reach the block edges by
 * inheritance, which draws them dashed and flowing. It looks like a broken edit of an
 * `animation: none` rule; settling it changes the reduced-motion rendering, so it needs an
 * owner decision.
 */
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

  .rc-conveyor {
    animation: none;
  }
}
</style>
