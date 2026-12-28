<script setup lang="ts">
import { computed } from 'vue'

import { segments } from './shared/marks'

/** Plain text in which words in backticks render as inline code. */
const props = defineProps<{
  text: string
  /** Classes of each `<code>` segment. */
  codeClass?: string | string[]
}>()

const parts = computed(() => segments(props.text))
</script>

<template>
  <template v-for="(segment, index) in parts" :key="index">
    <code v-if="segment.code" :class="codeClass">{{ segment.part }}</code>
    <span v-else>{{ segment.part }}</span>
  </template>
</template>
