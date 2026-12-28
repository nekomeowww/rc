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
  <div class="rc-mark-list">
    <div v-if="title" class="rc-mark-list-title">
      {{ title }}
    </div>
    <ul :class="{ 'is-columns': columns }" :style="columns ? { '--rc-mark-list-column': columns } : undefined">
      <li v-for="item in items" :key="item.text">
        <MarkIcon :mark="item.mark" :label="labels?.[item.mark]" />
        <span><component :is="segment.code ? 'code' : 'span'" v-for="(segment, index) in segments(item.text)" :key="index">{{ segment.part }}</component></span>
      </li>
    </ul>
  </div>
</template>

<style scoped>
.rc-mark-list-title {
  margin-bottom: 0.375rem;
  font-size: 0.75rem;
  font-weight: 600;
  color: hsl(var(--muted-foreground) / 0.85);
}

.rc-mark-list ul {
  display: flex;
  flex-direction: column;
  gap: 0.375rem;
  margin: 0;
  padding: 0;
  list-style: none;
}

.rc-mark-list ul.is-columns {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(min(100%, var(--rc-mark-list-column)), 1fr));
  gap: 0.375rem 1.25rem;
}

.rc-mark-list li {
  display: flex;
  align-items: flex-start;
  gap: 0.5rem;
  margin: 0;
  font-size: 0.8125rem;
  line-height: 1.45;
  color: hsl(var(--foreground) / 0.85);
}

.rc-mark-list li :deep(.rc-mark) {
  margin-top: 0.0625rem;
}

.rc-mark-list code {
  font-size: 0.75rem;
}
</style>
