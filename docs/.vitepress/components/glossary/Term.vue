<script setup lang="ts">
/**
 * A glossary term in prose: its icon and name in the term's colour, linked to the best page
 * for it, with a preview card of its summary and its concept, guide, and reference links.
 *
 * Pages write it through the term's own global component (`./register.ts`):
 *
 *   <RcRepository />                    the term's name in the page's locale
 *   <RcWorktree>Worktrees</RcWorktree>  other text
 *   <KubernetesPod plain />             no link, only the preview
 *
 * `<Term name="Worktree" />` does the same by id, name, or alias, for places that pick the
 * term at run time. An unknown name renders as plain text and logs a warning in development.
 * An `iconOnly` term (a language such as Python) renders as its logo and plain text.
 */
import { useData } from 'vitepress'
import { computed } from 'vue'

import Peekable from '../shared/Peekable.vue'
import { findTerm, primaryTermLink, termTone } from '.'
import { pageLocale, resolveTermLink } from './links'
import TermDetails from './TermDetails.vue'
import TermIcon from './TermIcon.vue'
import TermName from './TermName.vue'
import { toneClasses } from './tones'

const props = defineProps<{
  /** Id, component name, name, or alias of a glossary term. */
  name: string
  /** Renders no link. */
  plain?: boolean
}>()

const { page } = useData()

const term = computed(() => findTerm(props.name))
if (import.meta.env.DEV && !term.value)
  console.warn(`[Term] Unknown glossary term "${props.name}" on ${page.value.relativePath}. Add it under .vitepress/components/glossary/terms/.`)

const locale = computed(() => pageLocale(page.value.relativePath))
const termName = computed(() => term.value?.name[locale.value] ?? props.name)
const href = computed(() => {
  if (!term.value || props.plain)
    return undefined
  const link = primaryTermLink(term.value)
  return link ? resolveTermLink(link, page.value.relativePath) : undefined
})
</script>

<template>
  <span v-if="!term"><slot>{{ termName }}</slot></span>
  <span v-else-if="term.iconOnly" class="rc-term-plain"><TermIcon :term="term" class="rc-term-plain-icon" /><slot>{{ termName }}</slot></span>
  <Peekable
    v-else
    class="rc-term"
    :class="toneClasses[termTone(term)]"
    :data-kind="term.kind"
    :href="href"
    :label="termName"
  >
    <TermIcon :term="term" class="rc-peek-icon" /><span><slot>{{ termName }}</slot></span>
    <template #peek="{ close }">
      <TermName :term="term" :name="termName" class="rc-term-card-name" />
      <TermDetails :term="term" :relative-path="page.relativePath" :links="!plain" @navigate="close?.()" />
    </template>
  </Peekable>
</template>

<style>
/* An icon-only term reads as a word with its logo in front, and wraps with the text after it. */
.rc-term-plain {
  white-space: nowrap;
}

.rc-term-plain-icon {
  margin-right: 0.25em;
  vertical-align: -0.125em;
}

.rc-term-card-name {
  margin-bottom: 0.25rem;
  font-size: 0.9375rem;
}

/*
 * Technologies are not coloured: their logo is grey until hover, focus, or an open card
 * shows its own colours. The filter sits on the icon wrapper, so a logo's own filter (the
 * dark runc mark) still applies inside it.
 */
.rc-term[data-kind='tech'] .rc-term-icon {
  filter: grayscale(1);
  opacity: 0.75;
  transition: filter 0.15s ease, opacity 0.15s ease;
}

.rc-term[data-kind='tech']:is(:hover, :has(> [data-state$='open']), :has(> :focus-visible)) .rc-term-icon {
  filter: none;
  opacity: 1;
}

@media (prefers-reduced-motion: reduce) {
  .rc-term[data-kind='tech'] .rc-term-icon {
    transition: none;
  }
}
</style>
