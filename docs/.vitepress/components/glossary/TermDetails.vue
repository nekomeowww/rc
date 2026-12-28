<script setup lang="ts">
import type { GlossaryTerm } from '.'

import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

import { pageLocale, resolveTermLinks } from './links'

/*
 * The body of a glossary term's popover or drawer: its summary and its concept, guide, and
 * reference links. The chip drawer (`Term.vue`) and the diagram popovers (`mermaid.ts`)
 * show the same body.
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

const { t } = useI18n()

// NOTICE: the link items take `m-0!` because `.docs-article :where(li + li)` in
// `theme/rc.css` loads after the utilities and wins at the same specificity, which matters in
// a diagram popover, rendered in place inside the article.

const locale = computed(() => pageLocale(props.relativePath))
const resolved = computed(() => props.links ? resolveTermLinks(props.term, props.relativePath) : [])

const linkIcons = {
  concept: 'i-lucide-book-open',
  guide: 'i-lucide-compass',
  reference: 'i-lucide-file-text',
} as const
</script>

<template>
  <div>
    <p :class="['m-0', 'text-[0.75rem]', 'font-semibold', 'text-[hsl(var(--muted-foreground))]']">
      {{ t(`rc.glossary.term-details.kinds.${term.kind}`) }}<template v-if="term.proposed">
        · {{ t('rc.glossary.term-details.proposed') }}
      </template>
    </p>
    <p :class="['mt-1', 'mb-0', 'mx-0']">
      {{ term.summary[locale] }}
    </p>
    <ul v-if="resolved.length" :class="['flex', 'flex-wrap', 'gap-1.5', 'mt-3', 'mb-0', 'mx-0', 'p-0', 'list-none']">
      <li v-for="link in resolved" :key="link.kind" class="m-0!">
        <a
          :href="link.href"
          :target="link.external ? '_blank' : undefined"
          :rel="link.external ? 'noreferrer' : undefined"
          :class="[
            'inline-flex',
            'items-center',
            'gap-1.5',
            'py-1',
            'px-2.5',
            'rounded-full',
            'bg-[hsl(var(--muted))]',
            'text-[hsl(var(--foreground))]',
            'text-[0.8125rem]',
            'font-medium',
            'no-underline',
            'transition-[background-color,color]',
            'duration-150',
            'ease-[ease]',
            'hover:bg-[hsl(var(--rc-accent)/0.14)]',
            'hover:text-[hsl(var(--rc-accent-text))]',
            'focus-visible:[outline:2px_solid_hsl(var(--rc-accent))]',
            'focus-visible:outline-offset-2',
            'motion-reduce:transition-none',
          ]"
          @click="emit('navigate')"
        >
          <span :class="linkIcons[link.kind]" aria-hidden="true" />
          <span>{{ t(`rc.glossary.term-details.links.${link.kind}`) }}</span>
          <span v-if="link.external" :class="['i-lucide-arrow-up-right', 'opacity-60']" aria-hidden="true" />
        </a>
      </li>
    </ul>
  </div>
</template>
