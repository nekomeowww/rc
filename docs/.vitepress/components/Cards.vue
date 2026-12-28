<script setup lang="ts">
defineProps<{
  /** Minimum card width before the grid wraps, as a CSS length. */
  min?: string
}>()
</script>

<template>
  <div class="rc-cards not-prose" :style="min ? { '--rc-card-min': min } : undefined">
    <slot />
  </div>
</template>

<style scoped>
.rc-cards {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(min(100%, var(--rc-card-min, 15rem)), 1fr));
  gap: 0.75rem;
  margin: 1.5rem 0 2rem;
}
</style>
