<script setup lang="ts">
import type { ComponentItem } from './types'

/*
 * The title of a component, optionally after its icon: the descriptive words, then the
 * program or package name as a coloured mono token. Colours come from the card's tone.
 */
defineProps<{
  item: ComponentItem
  /** Sets `--rc-tone` and `--rc-tone-text`: from `itemToneClass`. */
  toneClass: string
  /** Shows the icon in a tinted box before the title. */
  withIcon?: boolean
}>()
</script>

<!--
  NOTICE: `!` marks the utilities of the token that must beat the article's inline `code` rule
  in `theme/rc.css` (`.docs-article :not(pre) > code`), which would add a border and grey.
-->
<template>
  <span :class="[toneClass, 'inline-flex items-center gap-2.5', 'min-w-0']">
    <span
      v-if="withIcon"
      :class="[
        'inline-flex flex-none items-center justify-center',
        'size-8',
        'rounded-[0.5625rem]',
        'bg-[color-mix(in_srgb,var(--rc-tone,#8b5cf6)_16%,transparent)]',
        'text-[1rem]',
        'text-[var(--rc-tone-text,currentColor)]',
      ]"
      aria-hidden="true"
    ><span :class="item.icon" /></span>
    <span class="min-w-0">
      <span v-if="item.name">{{ item.name }}</span>
      <template v-if="item.name && item.code">{{ ' ' }}</template>
      <code
        v-if="item.code"
        :class="[
          '!py-[0.0625rem] !px-1.5',
          '!border-0',
          '!rounded-md',
          '!bg-[color-mix(in_srgb,var(--rc-tone,#8b5cf6)_14%,transparent)]',
          '!text-[var(--rc-tone-text,currentColor)]',
          '[font-family:var(--vp-font-family-mono,ui-monospace,monospace)]',
          '!text-[0.875em] !font-semibold',
          'whitespace-nowrap',
        ]"
      >{{ item.code }}</code>
    </span>
  </span>
</template>
