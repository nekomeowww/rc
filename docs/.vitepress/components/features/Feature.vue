<script setup lang="ts">
import type { RuntimeLogoName } from '../logos/RuntimeLogo.vue'
import type { Mark, MarkItem } from '../shared/marks'

import { computed } from 'vue'

import { usePageLink } from '../../composables/use-page-link'
import {
  cardArrowClasses,
  cardBadgeClasses,
  cardHeadClasses,
  cardKindClasses,
  cardRootClasses,
  cardTitleClasses,
} from '../card-classes'
import RuntimeLogo from '../logos/RuntimeLogo.vue'
import MarkList from '../shared/MarkList.vue'

export type FeatureTone =
  | 'violet'
  | 'amber'
  | 'emerald'
  | 'cyan'
  | 'blue'
  | 'rose'
  | 'fuchsia'
  | 'lime'
  | 'orange'
  | 'sky'
  | 'zinc'

const props = withDefaults(defineProps<{
  /** An UnoCSS icon class, such as `i-lucide-git-branch` or `i-mingcute-linux-fill`. */
  icon?: string
  /** A runtime's own mark instead of an icon. */
  logo?: RuntimeLogoName
  title: string
  /** A small muted label above the title, such as `Runtime` or `Platform`. */
  kind?: string
  /** Page the item opens: a relative Markdown path, an absolute site path, or a URL. */
  link?: string
  /** Short labels after the title, such as `['Experimental', 'Headless']`. */
  badges?: string[]
  /** Colour of the icon. Defaults to the rc violet. */
  tone?: FeatureTone
  /** Supported, unsupported, and caution lines under the body (see `shared/marks.ts`). */
  items?: MarkItem[]
  /** Screen reader words of the marks, such as "Supported:". */
  markLabels?: Partial<Record<Mark, string>>
}>(), {
  tone: 'violet',
})

/*
 * Each tone sets a hue and a saturation factor; the icon colour derives from them, deeper on
 * a light page and lighter on a dark one (see `toneColorClasses`).
 */
const toneClasses: Record<FeatureTone, string[]> = {
  violet: ['[--rc-tone-h:262]', '[--rc-tone-s:1]'],
  amber: ['[--rc-tone-h:38]', '[--rc-tone-s:1]'],
  emerald: ['[--rc-tone-h:155]', '[--rc-tone-s:0.8]'],
  cyan: ['[--rc-tone-h:188]', '[--rc-tone-s:0.9]'],
  blue: ['[--rc-tone-h:217]', '[--rc-tone-s:1]'],
  rose: ['[--rc-tone-h:347]', '[--rc-tone-s:0.9]'],
  fuchsia: ['[--rc-tone-h:292]', '[--rc-tone-s:0.85]'],
  lime: ['[--rc-tone-h:84]', '[--rc-tone-s:0.8]'],
  orange: ['[--rc-tone-h:24]', '[--rc-tone-s:1]'],
  sky: ['[--rc-tone-h:199]', '[--rc-tone-s:0.95]'],
  zinc: ['[--rc-tone-h:240]', '[--rc-tone-s:0.08]'],
}

const toneColorClasses = [
  '[--rc-tone-fg:hsl(var(--rc-tone-h)_calc(var(--rc-tone-s)*70%)_42%)]',
  'dark:[--rc-tone-fg:hsl(var(--rc-tone-h)_calc(var(--rc-tone-s)*85%)_70%)]',
]

const { href, isExternal } = usePageLink(() => props.link)

/*
 * Like `Card.vue` on the page, except that a hovered feature keeps the light-mode accent
 * tint in dark mode too.
 */
const rootClasses = computed(() => [
  // `rc-feature` and `is-link` stay for the hover outline in `theme/rc.css`.
  'rc-feature',
  ...href.value ? ['is-link', 'group/card'] : [],
  ...toneClasses[props.tone],
  ...toneColorClasses,
  ...cardRootClasses,
  'bg-secondary/85',
  'dark:bg-secondary/55',
  ...href.value
    ? [
        'hover:bg-[hsl(var(--rc-accent)/0.1)]',
        'focus-visible:bg-[hsl(var(--rc-accent)/0.1)]',
        'dark:hover:bg-[hsl(var(--rc-accent)/0.1)]',
        'dark:focus-visible:bg-[hsl(var(--rc-accent)/0.1)]',
      ]
    : [],
])
</script>

<template>
  <component
    :is="href ? 'a' : 'div'"
    :href="href"
    :target="isExternal ? '_blank' : undefined"
    :rel="isExternal ? 'noreferrer' : undefined"
    :class="rootClasses"
  >
    <span :class="cardHeadClasses">
      <span
        :class="[
          'inline-flex',
          'flex-none',
          'items-center',
          'justify-center',
          'w-[1.375rem]',
          'h-[1.375rem]',
          'text-[1.1875rem]',
          'leading-none',
          'text-[var(--rc-tone-fg)]',
          '[transition:transform_0.3s_cubic-bezier(0.34,1.56,0.64,1)]',
          'motion-reduce:transition-none',
          href ? 'motion-safe:group-hover/card:scale-110' : '',
        ]"
        aria-hidden="true"
      >
        <RuntimeLogo v-if="logo" :name="logo" :size="22" />
        <span v-else-if="icon" :class="icon" />
      </span>
      <span :class="cardTitleClasses(!!href)">
        {{ title }}
        <template v-if="!kind">
          <span v-for="(label, index) in badges" :key="label" :class="cardBadgeClasses(index, true)">{{ label }}</span>
        </template>
      </span>
      <span v-if="href" :class="cardArrowClasses(isExternal)" aria-hidden="true" />
    </span>
    <!-- With a kind label, the badges sit beside it, so a narrow title keeps one line. -->
    <span v-if="kind" :class="cardKindClasses">
      {{ kind }}
      <span v-for="(label, index) in badges" :key="label" :class="cardBadgeClasses(index, false)">{{ label }}</span>
    </span>
    <span
      v-if="$slots.default"
      :class="[
        'text-[0.875rem]',
        'leading-[1.55]',
        'text-muted-foreground',
        '[&_p]:m-0',
        '[&_code]:text-[0.8125rem]',
      ]"
    >
      <slot />
    </span>
    <MarkList
      v-if="items?.length"
      :class="[
        'mt-0.5',
        'pt-2.5',
        'border-t',
        'border-[hsl(var(--border)/0.7)]',
      ]"
      :items="items"
      :labels="markLabels"
    />
  </component>
</template>
