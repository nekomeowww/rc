<script setup lang="ts">
import { useIntersectionObserver, useMediaQuery, useTimeoutFn } from '@vueuse/core'
import { onMounted, ref, useTemplateRef } from 'vue'

defineProps<{
  /** Minimum tile width before the grid wraps, as a CSS length. */
  min?: string
}>()

/*
 * The tiles rise in one after another the first time the grid scrolls into view. Without
 * JavaScript, before hydration, and under reduced motion they are simply there.
 * `idle`: no effect; `pending`: hidden until the grid scrolls into view; `revealing`: rising
 * in, each tile delayed by its index.
 */
type Reveal = 'idle' | 'pending' | 'revealing'

const grid = useTemplateRef<HTMLElement>('grid')
const reveal = ref<Reveal>('idle')
const reducedMotion = useMediaQuery('(prefers-reduced-motion: reduce)')

// Drop the staggered transition afterwards, so hover effects respond at once.
const { start: settle } = useTimeoutFn(() => {
  reveal.value = 'idle'
}, 1400, { immediate: false })

const { resume, stop, isSupported } = useIntersectionObserver(grid, (entries) => {
  if (!entries.some(entry => entry.isIntersecting))
    return
  stop()
  reveal.value = 'revealing'
  settle()
}, { threshold: 0.1, immediate: false })

onMounted(() => {
  const el = grid.value
  if (!el || !isSupported.value || reducedMotion.value)
    return

  // The tiles are slotted children, so their stagger index goes on the DOM directly.
  Array.from(el.children as HTMLCollectionOf<HTMLElement>)
    .forEach((tile, index) => tile.style.setProperty('--rc-i', String(Math.min(index, 14))))
  reveal.value = 'pending'
  resume()
})

/*
 * The selectors name `data-reveal` so they outrank the tiles' own `transition` utilities,
 * as the scoped `.rc-feature-grid.is-revealing > *` rule did.
 */
const revealClasses = [
  '[&[data-reveal=pending]>*]:opacity-0',
  '[&[data-reveal=pending]>*]:[transform:translateY(10px)]',
  // One shorthand with the delays inside, so no second rule can reset them.
  '[&[data-reveal=revealing]>*]:[transition:opacity_0.5s_ease_calc(var(--rc-i,0)*45ms),transform_0.5s_cubic-bezier(0.22,1,0.36,1)_calc(var(--rc-i,0)*45ms)]',
]
</script>

<template>
  <div
    ref="grid"
    :data-reveal="reveal === 'idle' ? undefined : reveal"
    :class="[
      'not-prose',
      'grid',
      'grid-cols-[repeat(auto-fill,minmax(min(100%,var(--rc-feature-min,16rem)),1fr))]',
      'gap-3',
      'mt-6',
      'mb-8',
      ...revealClasses,
    ]"
    :style="min ? { '--rc-feature-min': min } : undefined"
  >
    <slot />
  </div>
</template>
