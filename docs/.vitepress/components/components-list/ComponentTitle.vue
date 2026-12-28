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

<template>
  <span class="rc-cl-title" :class="toneClass">
    <span v-if="withIcon" class="rc-cl-icon" aria-hidden="true"><span :class="item.icon" /></span>
    <span class="rc-cl-title-text">
      <span v-if="item.name" class="rc-cl-title-name">{{ item.name }}</span>
      <template v-if="item.name && item.code">{{ ' ' }}</template>
      <code v-if="item.code" class="rc-cl-token">{{ item.code }}</code>
    </span>
  </span>
</template>

<!--
  NOTICE: global, because the tones and tokens also paint content that DetailPopover
  teleports into its drawer and that Mermaid renders around a diagram.
-->
<style>
.rc-cl-tone-violet {
  --rc-tone: #8b5cf6;
  --rc-tone-text: #6d28d9;
}

.rc-cl-tone-teal {
  --rc-tone: #14b8a6;
  --rc-tone-text: #0f766e;
}

.rc-cl-tone-sky {
  --rc-tone: #0ea5e9;
  --rc-tone-text: #0369a1;
}

.rc-cl-tone-amber {
  --rc-tone: #f59e0b;
  --rc-tone-text: #b45309;
}

.dark .rc-cl-tone-violet {
  --rc-tone-text: #c4b5fd;
}

.dark .rc-cl-tone-teal {
  --rc-tone-text: #5eead4;
}

.dark .rc-cl-tone-sky {
  --rc-tone-text: #7dd3fc;
}

.dark .rc-cl-tone-amber {
  --rc-tone-text: #fcd34d;
}

.rc-cl-title {
  display: inline-flex;
  align-items: center;
  gap: 0.625rem;
  min-width: 0;
}

.rc-cl-title-text {
  min-width: 0;
}

.rc-cl-icon {
  display: inline-flex;
  flex: none;
  align-items: center;
  justify-content: center;
  width: 2rem;
  height: 2rem;
  border-radius: 0.5625rem;
  background: color-mix(in srgb, var(--rc-tone, #8b5cf6) 16%, transparent);
  font-size: 1rem;
  color: var(--rc-tone-text, currentColor);
}

/* `.rc-cl-title` outranks the article's inline `code` rule, which would add a border and grey. */
.rc-cl-title .rc-cl-token {
  padding: 0.0625rem 0.375rem;
  border: 0;
  border-radius: 0.375rem;
  background: color-mix(in srgb, var(--rc-tone, #8b5cf6) 14%, transparent);
  color: var(--rc-tone-text, currentColor);
  font-family: var(--vp-font-family-mono, ui-monospace, monospace);
  font-size: 0.875em;
  font-weight: 600;
  white-space: nowrap;
}
</style>
