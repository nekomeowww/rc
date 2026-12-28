<script setup lang="ts">
/**
 * A grid of `SummaryCard`s. Every card spans the same four rows of this grid (head,
 * subtitle, chips, body) through CSS subgrid, so the chips, the divider, and the body start
 * at one height across a row of cards even when a title or subtitle wraps.
 */
defineProps<{
  /** Accessible name of the list. */
  label?: string
  /** Render an ordered list, for cards whose order means something, such as levels. */
  ordered?: boolean
  /** Minimum card width before the grid wraps, as a CSS length. */
  min?: string
}>()
</script>

<!--
  NOTICE: the margins take `!` because `.docs-article :where(ul, ol)` in `theme/rc.css` loads
  after the utilities and wins at the same specificity.
-->
<template>
  <component
    :is="ordered ? 'ol' : 'ul'"
    :class="[
      'not-prose',
      'grid',
      'grid-cols-[repeat(auto-fit,minmax(min(100%,var(--rc-summary-min,14rem)),1fr))]',
      'gap-[0.875rem]',
      'mt-6!',
      'mx-0!',
      'mb-8!',
      'p-0',
      'list-none',
    ]"
    :aria-label="label"
    :style="min ? { '--rc-summary-min': min } : undefined"
  >
    <slot />
  </component>
</template>
