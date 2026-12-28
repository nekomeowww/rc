<script setup lang="ts">
// A numbered list of steps joined by a vertical line. Each child is a `<Step>`; the number
// comes from a CSS counter, so steps renumber themselves when one is added or removed.
</script>

<template>
  <!-- NOTICE: `!` on the margins because the article's list rule in `theme/rc.css` outranks a utility. -->
  <ol
    :class="[
      'not-prose',
      '[counter-reset:rc-step]',
      'mt-[1.75rem]!',
      'mb-8!',
      'mx-0',
      'p-0',
      'list-none',
    ]"
  >
    <slot />
  </ol>
</template>
