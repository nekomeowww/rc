<script setup lang="ts">
import type { Mark } from './marks'

// NOTICE: the class names stay in this `.vue` file. The UnoCSS Vite pipeline only extracts
// classes from the files it transforms, and its default filter skips `.ts` modules, so icons
// named only in a `.ts` file ship without CSS.
const markIcons: Record<Mark, string> = {
  yes: 'i-mingcute-check-circle-fill',
  no: 'i-mingcute-close-circle-fill',
  partial: 'i-mingcute-warning-fill',
  unknown: 'i-mingcute-question-fill',
}

/**
 * One support mark (see `marks.ts`). `label` is read by screen readers only; leave it out
 * when the text next to the mark already says the same.
 */
defineProps<{
  mark: Mark
  label?: string
}>()
</script>

<template>
  <span class="rc-mark" :class="[markIcons[mark], `is-${mark}`]" aria-hidden="true" />
  <span v-if="label" class="rc-mark-label">{{ label }}</span>
</template>

<style>
/*
 * Unscoped, so the colours switch with `.dark` on `<html>`. Green, red, and amber keep about
 * 4.5:1 on the light and the dark card surface.
 */
.rc-mark {
  display: inline-block;
  flex: none;
  width: 1rem;
  height: 1rem;
  vertical-align: -0.1875em;
}

.rc-mark.is-yes {
  color: hsl(152 62% 36%);
}

.rc-mark.is-no {
  color: hsl(0 68% 50%);
}

.rc-mark.is-partial {
  color: hsl(36 92% 42%);
}

.rc-mark.is-unknown {
  color: hsl(var(--muted-foreground) / 0.8);
}

.dark .rc-mark.is-yes {
  color: hsl(152 55% 58%);
}

.dark .rc-mark.is-no {
  color: hsl(0 80% 70%);
}

.dark .rc-mark.is-partial {
  color: hsl(40 95% 62%);
}

.rc-mark-label {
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
</style>
