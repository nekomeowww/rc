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
  <span :class="['inline-flex', 'items-start', 'gap-1.5', 'text-left']"><MarkIcon :mark="mark" class="mt-[0.25em]" /><span v-if="$slots.default"><slot /></span></span>
</template>
