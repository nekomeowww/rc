<script setup lang="ts">
import type { GlossaryTerm } from '.'

import { termTone } from '.'
import TermIcon from './TermIcon.vue'
import { toneVarsClass } from './tones'

/**
 * A term's icon and name in its colour, without a tint: the heading of its preview card.
 * Technologies keep their neutral text but show their logo in colour.
 */
defineProps<{
  term: GlossaryTerm
  /** The shown name. */
  name: string
}>()
</script>

<template>
  <span
    :class="[
      'inline-flex',
      'items-center',
      'gap-[0.375em]',
      'font-semibold',
      toneVarsClass(termTone(term)),
      term.kind === 'tech' ? 'text-[hsl(var(--foreground))]' : 'text-[var(--rc-tone-text)]',
    ]"
  >
    <TermIcon :term="term" /><span>{{ name }}</span>
  </span>
</template>
