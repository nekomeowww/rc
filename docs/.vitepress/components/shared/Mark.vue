<script setup lang="ts">
import type { Mark } from './marks'

import MarkIcon from './MarkIcon.vue'

/**
 * An inline support mark with its word, for Markdown tables:
 * `<Mark mark="yes">Yes</Mark>`. The slot is the visible word, so screen readers read it too.
 */
defineProps<{
  mark: Mark
}>()
</script>

<template>
  <span class="rc-mark-inline"><MarkIcon :mark="mark" /><span v-if="$slots.default"><slot /></span></span>
</template>

<style scoped>
.rc-mark-inline {
  display: inline-flex;
  align-items: flex-start;
  gap: 0.375rem;
  text-align: left;
}

.rc-mark-inline :deep(.rc-mark) {
  margin-top: 0.25em;
}
</style>
