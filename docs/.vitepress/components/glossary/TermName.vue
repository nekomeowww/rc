<script setup lang="ts">
import type { GlossaryTerm } from '.'

import { termTone } from '.'
import TermIcon from './TermIcon.vue'
import { toneClasses } from './tones'

/** A term's icon and name in its colour, without a tint: the heading of its preview card. */
defineProps<{
  term: GlossaryTerm
  /** The shown name. */
  name: string
}>()
</script>

<template>
  <span class="rc-term-name" :class="toneClasses[termTone(term)]" :data-kind="term.kind">
    <TermIcon :term="term" /><span>{{ name }}</span>
  </span>
</template>

<style>
.rc-term-name {
  display: inline-flex;
  align-items: center;
  gap: 0.375em;
  font-weight: 600;
}

/* Technologies keep their neutral text but show their logo in colour in a card. */
.rc-term-name[data-kind='tech'] {
  color: hsl(var(--foreground));
}
</style>
