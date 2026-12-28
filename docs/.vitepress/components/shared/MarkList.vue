<script setup lang="ts">
import type { Mark, MarkItem } from './marks'

import MarkIcon from './MarkIcon.vue'
import { segments } from './marks'

/**
 * A list of supported, unsupported, and caution lines, each with its mark (see `marks.ts`).
 * `labels` are screen reader words for the marks, such as "Supported:".
 */
defineProps<{
  items: MarkItem[]
  /** A small muted heading above the list. */
  title?: string
  labels?: Partial<Record<Mark, string>>
  /** Flow the lines into as many columns of at least this width as fit, as a CSS length. */
  columns?: string
}>()
</script>

<template>
  <div>
    <div v-if="title" :class="['mb-1.5', 'text-[0.75rem]', 'font-semibold', 'text-[hsl(var(--muted-foreground)/0.85)]']">
      {{ title }}
    </div>
    <!--
      NOTICE: the list and its items take `!` on margin and colour because
      `.docs-article :where(ul, ol)`, `:where(li + li)`, and `:where(p, li)` in `theme/rc.css`
      load after the utilities and win at the same specificity.
    -->
    <ul
      :class="[
        'm-0!',
        'p-0',
        'list-none',
        ...columns
          ? ['grid', 'grid-cols-[repeat(auto-fill,minmax(min(100%,var(--rc-mark-list-column)),1fr))]', 'gap-[0.375rem_1.25rem]']
          : ['flex', 'flex-col', 'gap-1.5'],
      ]"
      :style="columns ? { '--rc-mark-list-column': columns } : undefined"
    >
      <li
        v-for="item in items"
        :key="item.text"
        :class="['flex', 'items-start', 'gap-2', 'm-0!', 'text-[0.8125rem]', 'leading-[1.45]', 'text-[hsl(var(--foreground)/0.85)]!']"
      >
        <MarkIcon :mark="item.mark" :label="labels?.[item.mark]" class="mt-[0.0625rem]" />
        <!-- NOTICE: `!` because `.docs-article :not(pre) > code` in `theme/rc.css` outranks one class. -->
        <span><component :is="segment.code ? 'code' : 'span'" v-for="(segment, index) in segments(item.text)" :key="index" :class="segment.code ? 'text-[0.75rem]!' : undefined">{{ segment.part }}</component></span>
      </li>
    </ul>
  </div>
</template>
