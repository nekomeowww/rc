<script setup lang="ts">
import type { GlossaryTerm } from '.'

import { computed } from 'vue'

import { glossaryLabels } from '.'
import { pageLocale, resolveTermLinks } from './links'

/*
 * The body of a glossary term's popover or drawer: its summary and its concept, guide, and
 * reference links. The chip drawer (`Term.vue`) and the diagram popovers
 * (`mermaidGlossary.ts`) show the same body.
 */
const props = withDefaults(defineProps<{
  term: GlossaryTerm
  /** Source path of the current page, from `useData().page.value.relativePath`. */
  relativePath: string
  /** Shows the links. A `plain` chip leaves them out. */
  links?: boolean
}>(), {
  links: true,
})

const emit = defineEmits<{
  /** A link was followed, so the caller can close its popover or drawer. */
  navigate: []
}>()

const locale = computed(() => pageLocale(props.relativePath))
const labels = computed(() => glossaryLabels[locale.value])
const resolved = computed(() => props.links ? resolveTermLinks(props.term, props.relativePath) : [])

const linkIcons = {
  concept: 'i-lucide-book-open',
  guide: 'i-lucide-compass',
  reference: 'i-lucide-file-text',
} as const
</script>

<template>
  <div class="rc-term-details">
    <p class="rc-term-details-kind">
      {{ labels.kinds[term.kind] }}<template v-if="term.proposed">
        · {{ labels.proposed }}
      </template>
    </p>
    <p class="rc-term-details-summary">
      {{ term.summary[locale] }}
    </p>
    <ul v-if="resolved.length" class="rc-term-details-links">
      <li v-for="link in resolved" :key="link.kind">
        <a
          :href="link.href"
          :target="link.external ? '_blank' : undefined"
          :rel="link.external ? 'noreferrer' : undefined"
          @click="emit('navigate')"
        >
          <span :class="linkIcons[link.kind]" aria-hidden="true" />
          <span>{{ labels[link.kind] }}</span>
          <span v-if="link.external" class="i-lucide-arrow-up-right rc-term-details-ext" aria-hidden="true" />
        </a>
      </li>
    </ul>
  </div>
</template>

<style>
.rc-term-details p {
  margin: 0;
}

.rc-term-details-kind {
  font-size: 0.75rem;
  font-weight: 600;
  color: hsl(var(--muted-foreground));
}

.rc-term-details-summary {
  margin-top: 0.25rem !important;
}

.rc-term-details-links {
  display: flex;
  flex-wrap: wrap;
  gap: 0.375rem;
  margin: 0.75rem 0 0;
  padding: 0;
  list-style: none;
}

.rc-term-details-links li {
  margin: 0;
}

.rc-term-details-links a {
  display: inline-flex;
  align-items: center;
  gap: 0.375rem;
  padding: 0.25rem 0.625rem;
  border-radius: 999px;
  background: hsl(var(--muted));
  color: hsl(var(--foreground));
  font-size: 0.8125rem;
  font-weight: 500;
  text-decoration: none;
  transition: background-color 0.15s ease, color 0.15s ease;
}

.rc-term-details-links a:hover {
  background: hsl(var(--rc-accent) / 0.14);
  color: hsl(var(--rc-accent-text));
}

.rc-term-details-links a:focus-visible {
  outline: 2px solid hsl(var(--rc-accent));
  outline-offset: 2px;
}

.rc-term-details-ext {
  opacity: 0.6;
}

@media (prefers-reduced-motion: reduce) {
  .rc-term-details-links a {
    transition: none;
  }
}
</style>
