<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'

defineProps<{
  /** Minimum tile width before the grid wraps, as a CSS length. */
  min?: string
}>()

const grid = ref<HTMLElement>()
let observer: IntersectionObserver | undefined
let settle: ReturnType<typeof setTimeout> | undefined

// The tiles rise in one after another the first time the grid scrolls into view. Without
// JavaScript, before hydration, and under reduced motion they are simply there.
onMounted(() => {
  const el = grid.value
  if (!el || typeof IntersectionObserver === 'undefined'
    || window.matchMedia('(prefers-reduced-motion: reduce)').matches)
    return

  const tiles = Array.from(el.children) as HTMLElement[]
  tiles.forEach((tile, index) => tile.style.setProperty('--rc-i', String(Math.min(index, 14))))
  el.classList.add('is-pending')

  observer = new IntersectionObserver((entries) => {
    if (!entries.some(entry => entry.isIntersecting))
      return
    observer?.disconnect()
    el.classList.add('is-revealing')
    el.classList.remove('is-pending')
    // Drop the staggered transition afterwards, so hover effects respond at once.
    settle = setTimeout(() => el.classList.remove('is-revealing'), 1400)
  }, { threshold: 0.1 })
  observer.observe(el)
})

onBeforeUnmount(() => {
  observer?.disconnect()
  clearTimeout(settle)
})
</script>

<template>
  <div ref="grid" class="rc-feature-grid not-prose" :style="min ? { '--rc-feature-min': min } : undefined">
    <slot />
  </div>
</template>

<style scoped>
.rc-feature-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(min(100%, var(--rc-feature-min, 16rem)), 1fr));
  gap: 0.75rem;
  margin: 1.5rem 0 2rem;
}

.rc-feature-grid.is-pending > :deep(*) {
  opacity: 0;
  transform: translateY(10px);
}

.rc-feature-grid.is-revealing > :deep(*) {
  transition:
    opacity 0.5s ease,
    transform 0.5s cubic-bezier(0.22, 1, 0.36, 1);
  transition-delay: calc(var(--rc-i, 0) * 45ms);
}
</style>
