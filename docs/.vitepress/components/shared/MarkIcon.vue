<script setup lang="ts">
import type { Mark } from './marks'

// NOTICE: the class names stay in this `.vue` file. The UnoCSS Vite pipeline only extracts
// classes from the files it transforms, and its default filter skips `.ts` modules, so icons
// named only in a `.ts` file ship without CSS.
// Green, red, and amber keep about 4.5:1 on the light and the dark card surface.
const markClasses: Record<Mark, string[]> = {
  yes: [
    'i-mingcute-check-circle-fill',
    'text-[hsl(152_62%_36%)]',
    'dark:text-[hsl(152_55%_58%)]',
  ],
  no: [
    'i-mingcute-close-circle-fill',
    'text-[hsl(0_68%_50%)]',
    'dark:text-[hsl(0_80%_70%)]',
  ],
  partial: [
    'i-mingcute-warning-fill',
    'text-[hsl(36_92%_42%)]',
    'dark:text-[hsl(40_95%_62%)]',
  ],
  unknown: [
    'i-mingcute-question-fill',
    'text-[hsl(var(--muted-foreground)/0.8)]',
  ],
}

/**
 * One support mark (see `marks.ts`). `label` is read by screen readers only; leave it out
 * when the text next to the mark already says the same. Attributes such as `class` go to
 * the mark, not the label.
 */
defineOptions({
  inheritAttrs: false,
})

defineProps<{
  mark: Mark
  label?: string
}>()
</script>

<template>
  <span
    v-bind="$attrs"
    :class="[
      'inline-block',
      'flex-none',
      'w-4',
      'h-4',
      'align-[-0.1875em]',
      ...markClasses[mark],
    ]"
    aria-hidden="true"
  />
  <span v-if="label" class="sr-only">{{ label }}</span>
</template>
