<script setup lang="ts">
import type { GlossaryTerm } from '.'

import RuntimeLogo from '../logos/RuntimeLogo.vue'

/** The icon of a glossary term: its runtime logo when it has one, or its icon class. */
defineProps<{
  term: GlossaryTerm
}>()
</script>

<template>
  <span :class="['rc-term-icon', 'inline-flex', 'flex-none', 'items-center', 'justify-center', 'w-[1em]', 'h-[1em]']" aria-hidden="true">
    <RuntimeLogo v-if="term.logo" :name="term.logo" :size="16" class="w-[1em] h-[1em]" />
    <!-- NOTICE: the devicon SSH mark is solid black and vanishes on a dark page. -->
    <span v-else :class="[term.icon, 'w-[1em]', 'h-[1em]', term.icon === 'i-devicon-ssh' && 'dark:[filter:invert(1)]']" />
  </span>
</template>
