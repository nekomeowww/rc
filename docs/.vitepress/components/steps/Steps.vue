<script setup lang="ts">
// A numbered list of steps joined by a vertical line. Each child is a `<Step>`; the number
// comes from a CSS counter, so steps renumber themselves when one is added or removed.
</script>

<template>
  <ol class="rc-steps not-prose">
    <slot />
  </ol>
</template>

<style>
.rc-steps {
  counter-reset: rc-step;
  margin: 1.75rem 0 2rem;
  padding: 0;
  list-style: none;
}
</style>
