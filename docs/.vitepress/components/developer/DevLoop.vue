<script setup lang="ts">
import type { LoopStep } from './types'

/*
 * A compact numbered pipeline: one tile per step, read left to right and wrapping on
 * narrow screens. The numbers come from the list order, so steps renumber themselves.
 */
defineProps<{
  steps: LoopStep[]
  /** Accessible name of the list. */
  label?: string
}>()
</script>

<template>
  <ol class="rc-loop not-prose" :aria-label="label">
    <li v-for="(step, index) in steps" :key="step.title" class="rc-loop-step">
      <div class="rc-loop-head">
        <span class="rc-loop-index">{{ index + 1 }}</span>
        <span class="rc-loop-icon" :class="step.icon" aria-hidden="true" />
      </div>
      <div class="rc-loop-title">
        {{ step.title }}
      </div>
      <code v-if="step.command" class="rc-loop-command">{{ step.command }}</code>
      <p v-if="step.desc" class="rc-loop-desc">
        {{ step.desc }}
      </p>
    </li>
  </ol>
</template>

<style scoped>
.rc-loop {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(10.5rem, 1fr));
  gap: 0.75rem;
  margin: 1.5rem 0 2rem;
  padding: 0;
  list-style: none;
}

.rc-loop-step {
  position: relative;
  display: flex;
  flex-direction: column;
  gap: 0.375rem;
  margin: 0;
  padding: 0.875rem 0.875rem 1rem;
  border-radius: 0.875rem;
  /* No border: a soft surface like `Card.vue`, with the accent tint on hover. */
  background: hsl(var(--secondary) / 0.85);
  transition: background-color 0.2s ease;
}

.rc-loop-step:hover {
  background: hsl(var(--rc-accent) / 0.08);
}

.rc-loop-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 0.25rem;
}

.rc-loop-index {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 1.5rem;
  height: 1.5rem;
  border-radius: 999px;
  background: hsl(var(--rc-accent) / 0.14);
  color: hsl(var(--rc-accent-text));
  font-size: 0.75rem;
  font-weight: 700;
  font-variant-numeric: tabular-nums;
}

.rc-loop-icon {
  width: 1.25rem;
  height: 1.25rem;
  color: hsl(var(--rc-accent-text));
}

.rc-loop-title {
  font-weight: 600;
  font-size: 0.9375rem;
  color: hsl(var(--foreground));
}

.rc-loop-command {
  align-self: flex-start;
  max-width: 100%;
  padding: 0.125rem 0.375rem;
  border: 0;
  border-radius: 0.375rem;
  background: hsl(var(--rc-accent) / 0.08);
  color: hsl(var(--rc-accent-text));
  font-size: 0.75rem;
  overflow-wrap: anywhere;
}

.rc-loop-desc {
  margin: 0;
  font-size: 0.8125rem;
  line-height: 1.5;
  color: hsl(var(--muted-foreground));
}

@media (prefers-reduced-motion: reduce) {
  .rc-loop-step {
    transition: none;
  }

  .rc-loop-step:hover {
    transform: none;
  }
}
</style>

<style>
/* Unscoped: dark mode is a class on `<html>`. */
.dark .rc-loop-step:not(:hover) {
  background: hsl(var(--secondary) / 0.55);
}
</style>
