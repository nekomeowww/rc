<script setup lang="ts">
import type { ConceptGroup, ConceptMapLabels } from './types'

import { animate, stagger, utils } from 'animejs'
import { useData } from 'vitepress'
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'

import { findTerm, termTone } from '../glossary'
import { toneVarsClass } from '../glossary/tones'
import DetailPopover from '../shared/DetailPopover.vue'
import { resolveLink } from '../shared/resolveLink'
import { formatLabel } from './types'

/*
 * A grid of concept groups, with a total term count. Each term opens a DetailPopover
 * with a short explanation, a link to its section on the page, and reference links.
 *
 * Colours: a chip whose name is a glossary term (name or alias, in any locale) takes the
 * term's tone (`glossary/tones.css`), as the term does in prose and in diagrams. A group
 * takes the tone of its first such term. Anything else keeps the site accent. Such a chip
 * also shows the term's icon instead of its own.
 */
const props = defineProps<{
  groups: ConceptGroup[]
  labels: ConceptMapLabels
}>()

const { page } = useData()

// A group with this many terms spans two grid columns, so its chips wrap into fewer rows.
const WIDE_GROUP_TERMS = 7

const totalTerms = computed(() => props.groups.reduce((sum, group) => sum + group.terms.length, 0))
const totalLabel = computed(() => formatLabel(props.labels.total, { count: totalTerms.value, groups: props.groups.length }))

// A chip name may add a translation in parentheses, such as `Revision（修订版本）`; the term
// is the name without it.
function findChipTerm(name: string) {
  return findTerm(name) ?? findTerm(name.replace(/\s*[（(][^）)]*[）)]\s*$/, ''))
}

// A chip of a glossary term shows the term's icon, as the term does in prose.
function chipIcon(term: { name: string, icon: string }) {
  return findChipTerm(term.name)?.icon ?? term.icon
}

function termToneClass(name: string) {
  const term = findChipTerm(name)
  return term ? toneVarsClass(termTone(term)) : undefined
}

function groupToneClass(group: ConceptGroup) {
  return group.terms.map(term => termToneClass(term.name)).find(Boolean)
}

function href(link: string) {
  return resolveLink(link, page.value.relativePath)
}

const root = ref<HTMLElement>()
let entrance: ReturnType<typeof animate>[] = []

onMounted(() => {
  const el = root.value
  if (!el || window.matchMedia('(prefers-reduced-motion: reduce)').matches)
    return

  // Inline transforms would make the fixed-position popovers inside a group position
  // against the group, so every animation removes its inline styles when it ends.
  entrance = [
    animate(el.querySelectorAll('.rc-cmap-group'), {
      opacity: [0, 1],
      y: [12, 0],
      duration: 420,
      delay: stagger(50),
      ease: 'outCubic',
      onComplete: self => utils.cleanInlineStyles(self),
    }),
    animate(el.querySelectorAll('.rc-cmap-chip'), {
      opacity: [0, 1],
      scale: [0.94, 1],
      duration: 300,
      delay: stagger(14, { start: 140 }),
      ease: 'outQuad',
      onComplete: self => utils.cleanInlineStyles(self),
    }),
  ]
})

onBeforeUnmount(() => {
  for (const animation of entrance)
    animation.revert()
})
</script>

<template>
  <section ref="root" class="rc-cmap not-prose">
    <div class="rc-cmap-grid">
      <div class="rc-cmap-summary">
        <span class="rc-cmap-total">{{ totalTerms }}</span>
        <span class="rc-cmap-total-label">{{ totalLabel }}</span>
        <span class="rc-cmap-hint">{{ labels.hint }}</span>
      </div>

      <div
        v-for="group in groups"
        :key="group.id"
        class="rc-cmap-group"
        :class="[groupToneClass(group), { 'is-proposed': group.proposed, 'is-wide': group.terms.length >= WIDE_GROUP_TERMS }]"
      >
        <a class="rc-cmap-group-head" :href="href(group.anchor)">
          <span class="rc-cmap-group-icon" aria-hidden="true"><span :class="group.icon" /></span>
          <span class="rc-cmap-group-title">{{ group.title }}</span>
          <span v-if="group.proposed" class="rc-cmap-badge">{{ labels.proposed }}</span>
          <span class="rc-cmap-count" :aria-label="formatLabel(labels.count, { count: group.terms.length })">
            {{ group.terms.length }}
          </span>
        </a>

        <ul class="rc-cmap-terms">
          <li v-for="term in group.terms" :key="term.name" class="rc-cmap-term" :class="termToneClass(term.name)">
            <DetailPopover :title="term.name" :close-label="labels.close" trigger-class="rc-cmap-chip">
              <template #trigger>
                <span class="rc-cmap-chip-icon" :class="chipIcon(term)" aria-hidden="true" />
                {{ term.name }}
              </template>

              <template #header>
                <span class="rc-cmap-pop-icon" :class="chipIcon(term)" aria-hidden="true" />
                <span>{{ term.name }}</span>
                <span v-if="group.proposed" class="rc-cmap-badge">{{ labels.proposed }}</span>
              </template>

              <template #default="{ close }">
                <p class="rc-cmap-pop-body">
                  {{ term.summary }}
                </p>
                <div class="rc-cmap-pop-links">
                  <a :href="href(term.anchor)" @click="close">
                    <span class="i-lucide-arrow-down-right" aria-hidden="true" />{{ labels.onPage }}
                  </a>
                  <a v-if="term.reference" :href="href(term.reference)">
                    <span class="i-lucide-book-open" aria-hidden="true" />{{ labels.reference }}
                  </a>
                  <a v-for="guide in term.guides ?? []" :key="guide.link" :href="href(guide.link)">
                    <span class="i-lucide-compass" aria-hidden="true" />{{ guide.text }}
                  </a>
                </div>
              </template>
            </DetailPopover>
          </li>
        </ul>
      </div>
    </div>
  </section>
</template>

<style scoped>
.rc-cmap {
  /* The accent, for groups and chips that name no glossary term. */
  --rc-tone: hsl(var(--rc-accent));
  --rc-tone-text: hsl(var(--rc-accent-text));
  margin: 1.5rem 0 2rem;
}

.rc-cmap-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(min(100%, 14.5rem), 1fr));
  grid-auto-flow: row dense;
  gap: 0.75rem;
}

.rc-cmap-summary {
  display: flex;
  flex-direction: column;
  justify-content: center;
  gap: 0.375rem;
  padding: 0.875rem 0.25rem;
}

.rc-cmap-total {
  font-size: 3rem;
  font-weight: 700;
  line-height: 1;
  font-variant-numeric: tabular-nums;
  color: hsl(var(--rc-accent-text));
}

.rc-cmap-total-label {
  font-weight: 600;
  line-height: 1.35;
  color: hsl(var(--foreground));
}

.rc-cmap-hint {
  font-size: 0.8125rem;
  line-height: 1.45;
  color: hsl(var(--muted-foreground));
}

.rc-cmap-group {
  display: flex;
  flex-direction: column;
  gap: 0.75rem;
  padding: 0.875rem;
  border-radius: 0.875rem;
  /* Three distinct levels: a faint neutral panel, a lighter resting chip, an accent open chip. */
  background: hsl(var(--muted) / 0.45);
}

.rc-cmap-group.is-wide {
  grid-column: span 2;
}

@media (max-width: 520px) {
  .rc-cmap-group.is-wide {
    grid-column: auto;
  }
}

.rc-cmap-group.is-proposed {
  background: repeating-linear-gradient(
    -45deg,
    hsl(var(--muted) / 0.4) 0 10px,
    hsl(var(--muted) / 0.22) 10px 20px
  );
}

.rc-cmap-group-head {
  display: flex;
  align-items: center;
  gap: 0.625rem;
  border-radius: 0.5rem;
  color: hsl(var(--foreground));
  text-decoration: none;
}

.rc-cmap-group-head:focus-visible {
  outline: 2px solid var(--rc-tone);
  outline-offset: 3px;
}

.rc-cmap-group-icon {
  display: inline-flex;
  flex: none;
  align-items: center;
  justify-content: center;
  width: 2rem;
  height: 2rem;
  border-radius: 0.5rem;
  background: color-mix(in srgb, var(--rc-tone) 16%, transparent);
  font-size: 1rem;
  color: var(--rc-tone-text);
}

.rc-cmap-group-title {
  flex: 1;
  min-width: 0;
  font-weight: 600;
  font-size: 0.9375rem;
}

.rc-cmap-group-head:hover .rc-cmap-group-title {
  color: var(--rc-tone-text);
}

.rc-cmap-count {
  flex: none;
  min-width: 1.5rem;
  padding: 0 0.375rem;
  border-radius: 999px;
  background: hsl(var(--background) / 0.8);
  font-size: 0.75rem;
  font-weight: 600;
  line-height: 1.5rem;
  text-align: center;
  font-variant-numeric: tabular-nums;
  color: hsl(var(--muted-foreground));
}

.rc-cmap-badge {
  flex: none;
  padding: 0 0.4375rem;
  border-radius: 999px;
  background: hsl(var(--rc-accent) / 0.12);
  font-size: 0.6875rem;
  font-weight: 600;
  line-height: 1.25rem;
  color: hsl(var(--rc-accent-text));
}

.rc-cmap-terms {
  display: flex;
  flex-wrap: wrap;
  gap: 0.375rem;
  margin: 0;
  padding: 0;
  list-style: none;
}

.rc-cmap-term {
  margin: 0;
}

.rc-cmap-terms :deep(.rc-cmap-chip) {
  display: inline-flex;
  align-items: center;
  gap: 0.375rem;
  padding: 0.25rem 0.625rem 0.25rem 0.5rem;
  border-radius: 999px;
  background: hsl(var(--background));
  font-size: 0.8125rem;
  line-height: 1.25rem;
  color: hsl(var(--foreground) / 0.9);
  cursor: pointer;
  transition: background-color 0.15s ease, color 0.15s ease, var(--rc-outline-transition);
}

:global(.dark) .rc-cmap-terms :deep(.rc-cmap-chip) {
  background: hsl(var(--foreground) / 0.07);
}

.rc-cmap-chip-icon {
  font-size: 0.875rem;
  color: var(--rc-tone-text);
}

.rc-cmap-terms :deep(.rc-cmap-chip:hover) {
  background: color-mix(in srgb, var(--rc-tone) 10%, hsl(var(--background)));
  outline-color: color-mix(in srgb, var(--rc-tone) 50%, transparent);
  outline-offset: 2px;
  color: hsl(var(--foreground));
}

:global(.dark) .rc-cmap-terms :deep(.rc-cmap-chip:hover) {
  background: color-mix(in srgb, var(--rc-tone) 16%, transparent);
}

/* The open chip: a stronger tint, a 2px outline offset by 2px, and text in the tone. */
.rc-cmap-terms :deep(.rc-cmap-chip[data-state='open']) {
  background: color-mix(in srgb, var(--rc-tone) 16%, hsl(var(--background)));
  outline: 2px solid color-mix(in srgb, var(--rc-tone) 75%, transparent);
  outline-offset: 2px;
  color: var(--rc-tone-text);
}

:global(.dark) .rc-cmap-terms :deep(.rc-cmap-chip[data-state='open']) {
  background: color-mix(in srgb, var(--rc-tone) 24%, transparent);
}

.rc-cmap-terms :deep(.rc-cmap-chip:focus-visible) {
  outline: 2px solid var(--rc-tone);
  outline-offset: 2px;
}

.rc-cmap-pop-icon {
  flex: none;
  font-size: 1rem;
  color: var(--rc-tone-text);
}

.rc-cmap-pop-body {
  margin: 0;
  color: hsl(var(--muted-foreground));
}

.rc-cmap-pop-links {
  display: flex;
  flex-wrap: wrap;
  gap: 0.25rem 0.875rem;
  margin-top: 0.75rem;
  padding-top: 0.625rem;
  border-top: 1px solid hsl(var(--border));
}

.rc-cmap-pop-links a {
  display: inline-flex;
  align-items: center;
  gap: 0.3125rem;
  font-weight: 500;
  color: hsl(var(--rc-accent-text));
  text-decoration: none;
}

.rc-cmap-pop-links a:hover {
  text-decoration: underline;
}

@media (prefers-reduced-motion: reduce) {
  .rc-cmap-terms :deep(.rc-cmap-chip),
  .rc-cmap-chip-icon {
    transition: none;
  }
}
</style>
