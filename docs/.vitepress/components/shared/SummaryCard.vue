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
  <li class="rc-summary" :style="{ '--rc-summary-tint': tint ?? 0 }">
    <div class="rc-summary-head">
      <div v-if="level && levels" class="rc-summary-meter" aria-hidden="true">
        <span v-for="step in levels" :key="step" class="rc-summary-meter-step" :class="{ 'is-on': step <= level }" />
      </div>
      <div class="rc-summary-title">
        <span v-if="icon" class="rc-summary-icon" aria-hidden="true"><span :class="icon" /></span>
        <span>{{ title }}</span>
      </div>
    </div>
    <div class="rc-summary-subtitle">
      <template v-if="subtitle">
        <component :is="segment.code ? 'code' : 'span'" v-for="(segment, i) in segments(subtitle)" :key="i">{{ segment.part }}</component>
      </template>
    </div>
    <div class="rc-summary-chips">
      <span v-if="chipsLabel && chips?.length" class="rc-summary-sr">{{ chipsLabel }}</span>
      <span v-for="chip in chips" :key="chip.label" class="rc-summary-chip">
        <RuntimeLogo v-if="chip.logo" :name="chip.logo" :size="18" aria-hidden="true" />
        <span v-else-if="chip.icon" :class="chip.icon" class="rc-summary-chip-icon" aria-hidden="true" />
        {{ chip.label }}
      </span>
    </div>
    <div class="rc-summary-body">
      <slot />
    </div>
  </li>
</template>

<style scoped>
/*
 * A soft surface like `Card.vue`, no border and no hover change. In a `SummaryCardGrid` the
 * card takes four rows of the grid as a subgrid; anywhere else it is a plain column.
 */
.rc-summary {
  display: grid;
  grid-template-rows: subgrid;
  grid-row: span 4;
  row-gap: 0.5rem;
  margin: 0;
  padding: 1rem 1.125rem 1.125rem;
  border-radius: 1rem;
  background:
    linear-gradient(hsl(var(--rc-accent) / calc(0.03 * var(--rc-summary-tint))), hsl(var(--rc-accent) / calc(0.03 * var(--rc-summary-tint)))),
    hsl(var(--secondary) / 0.85);
}

.rc-summary-head {
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
}

.rc-summary-meter {
  display: flex;
  gap: 0.25rem;
}

.rc-summary-meter-step {
  width: 1.5rem;
  height: 0.25rem;
  border-radius: 999px;
  background: hsl(var(--muted-foreground) / 0.2);
}

.rc-summary-meter-step.is-on {
  background: hsl(var(--rc-accent));
}

.rc-summary-title {
  display: flex;
  align-items: flex-start;
  gap: 0.625rem;
  font-size: 0.9375rem;
  font-weight: 600;
  line-height: 1.375rem;
  color: hsl(var(--foreground));
}

.rc-summary-icon {
  display: inline-flex;
  flex: none;
  align-items: center;
  justify-content: center;
  width: 1.375rem;
  height: 1.375rem;
  font-size: 1.1875rem;
  color: hsl(var(--rc-accent-text));
}

.rc-summary-subtitle {
  font-size: 0.8125rem;
  line-height: 1.45;
  color: hsl(var(--muted-foreground));
}

.rc-summary-chips {
  display: flex;
  flex-wrap: wrap;
  align-content: flex-start;
  gap: 0.375rem;
}

.rc-summary-chip {
  display: inline-flex;
  align-items: center;
  gap: 0.375rem;
  padding: 0.1875rem 0.625rem 0.1875rem 0.375rem;
  border-radius: 999px;
  background: hsl(var(--background) / 0.8);
  font-size: 0.8125rem;
  font-weight: 600;
  color: hsl(var(--foreground));
}

.rc-summary-chip-icon {
  font-size: 1rem;
  color: hsl(var(--rc-accent-text));
}

.rc-summary-body {
  display: flex;
  flex-direction: column;
  gap: 0.75rem;
  margin-top: 0.25rem;
  padding-top: 0.75rem;
  border-top: 1px solid hsl(var(--border) / 0.7);
}

.rc-summary-sr {
  position: absolute;
  width: 1px;
  height: 1px;
  margin: -1px;
  padding: 0;
  overflow: hidden;
  clip: rect(0, 0, 0, 0);
  white-space: nowrap;
  border: 0;
}

.rc-summary code {
  font-size: 0.75rem;
}
</style>

<style>
/* Unscoped: dark mode is a class on `<html>`. */
.dark .rc-summary {
  background:
    linear-gradient(hsl(var(--rc-accent) / calc(0.05 * var(--rc-summary-tint))), hsl(var(--rc-accent) / calc(0.05 * var(--rc-summary-tint)))),
    hsl(var(--secondary) / 0.55);
}
</style>
