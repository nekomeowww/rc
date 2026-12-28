<script setup lang="ts">
import type { RuntimeLogoName } from '../logos/RuntimeLogo.vue'

import RuntimeLogo from '../logos/RuntimeLogo.vue'
import { segments } from './marks'

/** A chip under the subtitle, such as a runtime with its logo. */
export interface SummaryChip {
  label: string
  logo?: RuntimeLogoName
  /** An UnoCSS icon class, used when there is no logo. */
  icon?: string
}

/**
 * A soft card with a head (an optional level meter or icon, and the title), a muted
 * subtitle, a row of chips, and a body under a divider, usually `MarkList`s. Put cards in a
 * `SummaryCardGrid`, which lines the four parts up across a row of cards.
 *
 * A soft surface like `Card.vue`, no border and no hover change. In a `SummaryCardGrid` the
 * card takes four rows of the grid as a subgrid; anywhere else it is a plain column. Each
 * `tint` step deepens the accent tint by `--rc-summary-step`, which is larger on dark pages.
 *
 * NOTICE: the card's `m-0` takes `!` because `.docs-article :where(li + li)` in
 * `theme/rc.css` loads after the utilities and wins at the same specificity.
 */
defineProps<{
  title: string
  /** An UnoCSS icon class before the title. */
  icon?: string
  /** Fills `level` of `levels` steps of a small meter above the title. */
  level?: number
  levels?: number
  /** Words in backticks render as code. */
  subtitle?: string
  chips?: SummaryChip[]
  /** Screen reader words before the chips, such as "Runtime". */
  chipsLabel?: string
  /** Deepens the accent tint of the surface, in steps of a few percent. */
  tint?: number
}>()
</script>

<template>
  <li
    :class="[
      'grid',
      'grid-rows-[subgrid]',
      '[grid-row:span_4]',
      'gap-y-2',
      'm-0!',
      'pt-4',
      'px-[1.125rem]',
      'pb-[1.125rem]',
      'rounded-2xl',
      '[--rc-summary-step:0.03]',
      'dark:[--rc-summary-step:0.05]',
      '[--rc-summary-surface:0.85]',
      'dark:[--rc-summary-surface:0.55]',
      '[background:linear-gradient(hsl(var(--rc-accent)/calc(var(--rc-summary-step)*var(--rc-summary-tint))),hsl(var(--rc-accent)/calc(var(--rc-summary-step)*var(--rc-summary-tint)))),hsl(var(--secondary)/var(--rc-summary-surface))]',
    ]"
    :style="{ '--rc-summary-tint': tint ?? 0 }"
  >
    <div :class="['flex', 'flex-col', 'gap-2']">
      <div v-if="level && levels" :class="['flex', 'gap-1']" aria-hidden="true">
        <span
          v-for="step in levels"
          :key="step"
          :class="[
            'w-6',
            'h-1',
            'rounded-full',
            step <= level ? 'bg-[hsl(var(--rc-accent))]' : 'bg-[hsl(var(--muted-foreground)/0.2)]',
          ]"
        />
      </div>
      <div :class="['flex', 'items-start', 'gap-2.5', 'text-[0.9375rem]', 'font-semibold', 'leading-[1.375rem]', 'text-[hsl(var(--foreground))]']">
        <span
          v-if="icon"
          :class="['inline-flex', 'flex-none', 'items-center', 'justify-center', 'w-[1.375rem]', 'h-[1.375rem]', 'text-[1.1875rem]', 'text-[hsl(var(--rc-accent-text))]']"
          aria-hidden="true"
        ><span :class="icon" /></span>
        <span>{{ title }}</span>
      </div>
    </div>
    <div :class="['text-[0.8125rem]', 'leading-[1.45]', 'text-[hsl(var(--muted-foreground))]']">
      <!-- NOTICE: `!` because `.docs-article :not(pre) > code` in `theme/rc.css` outranks one class. -->
      <template v-if="subtitle">
        <component :is="segment.code ? 'code' : 'span'" v-for="(segment, i) in segments(subtitle)" :key="i" :class="segment.code ? 'text-[0.75rem]!' : undefined">{{ segment.part }}</component>
      </template>
    </div>
    <div :class="['flex', 'flex-wrap', 'content-start', 'gap-1.5']">
      <span v-if="chipsLabel && chips?.length" class="sr-only">{{ chipsLabel }}</span>
      <span
        v-for="chip in chips"
        :key="chip.label"
        :class="[
          'inline-flex',
          'items-center',
          'gap-1.5',
          'py-[0.1875rem]',
          'pr-2.5',
          'pl-1.5',
          'rounded-full',
          'bg-[hsl(var(--background)/0.8)]',
          'text-[0.8125rem]',
          'font-semibold',
          'text-[hsl(var(--foreground))]',
        ]"
      >
        <RuntimeLogo v-if="chip.logo" :name="chip.logo" :size="18" aria-hidden="true" />
        <span v-else-if="chip.icon" :class="[chip.icon, 'text-[1rem]', 'text-[hsl(var(--rc-accent-text))]']" aria-hidden="true" />
        {{ chip.label }}
      </span>
    </div>
    <div :class="['flex', 'flex-col', 'gap-3', 'mt-1', 'pt-3', '[border-top:1px_solid_hsl(var(--border)/0.7)]']">
      <slot />
    </div>
  </li>
</template>
