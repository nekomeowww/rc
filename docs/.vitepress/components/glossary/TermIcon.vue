<script setup lang="ts">
import type { GlossaryTerm } from '.'

import RuntimeLogo from '../logos/RuntimeLogo.vue'

/** The icon of a glossary term: its runtime logo when it has one, or its icon class. */
defineProps<{
  term: GlossaryTerm
}>()
</script>

<template>
  <span class="rc-term-icon" aria-hidden="true">
    <RuntimeLogo v-if="term.logo" :name="term.logo" :size="16" />
    <span v-else :class="term.icon" />
  </span>
</template>

<style>
.rc-term-icon {
  display: inline-flex;
  flex: none;
  align-items: center;
  justify-content: center;
  width: 1em;
  height: 1em;
}

.rc-term-icon > span,
.rc-term-icon > .rc-runtime-logo {
  width: 1em;
  height: 1em;
}

/* NOTICE: the devicon SSH mark is solid black and vanishes on a dark page. */
.dark .rc-term-icon > .i-devicon-ssh {
  filter: invert(1);
}
</style>
