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

// NOTICE: the chip keeps the `rc-cmap-chip` class: `theme/rc.css` gives it the resting
// outline, the entrance animation finds it, and the state rules in `<style>` target it.
const chipClasses = [
  'rc-cmap-chip',
  'inline-flex items-center gap-1.5',
  'py-1 pr-2.5 pl-2',
  'rounded-full',
  'bg-background',
  'text-[0.8125rem] leading-5',
  'text-foreground/90',
  'cursor-pointer',
  '[transition:background-color_0.15s_ease,color_0.15s_ease,var(--rc-outline-transition)]',
  'motion-reduce:transition-none',
]

const badgeClasses = [
  'flex-none',
  'px-[0.4375rem]',
  'rounded-full',
  'bg-[hsl(var(--rc-accent)/0.12)]',
  'text-[0.6875rem] font-semibold leading-5',
  'text-[hsl(var(--rc-accent-text))]',
]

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

<!--
  NOTICE: `!` marks the utilities that must beat the `.docs-article` list and paragraph rules
  in `theme/rc.css`, which have the same specificity and load after UnoCSS.
-->
<template>
  <section
    ref="root"
    :class="[
      'rc-cmap',
      'not-prose',
      // The accent, for groups and chips that name no glossary term.
      '[--rc-tone:hsl(var(--rc-accent))] [--rc-tone-text:hsl(var(--rc-accent-text))]',
      'mt-6 mb-8',
    ]"
  >
    <div
      :class="[
        'grid grid-cols-[repeat(auto-fill,minmax(min(100%,14.5rem),1fr))] [grid-auto-flow:row_dense]',
        'gap-3',
      ]"
    >
      <div :class="['flex flex-col justify-center gap-1.5', 'py-3.5 px-1']">
        <span
          :class="[
            'text-[3rem] font-bold leading-none',
            '[font-variant-numeric:tabular-nums]',
            'text-[hsl(var(--rc-accent-text))]',
          ]"
        >{{ totalTerms }}</span>
        <span :class="['font-semibold leading-[1.35]', 'text-foreground']">{{ totalLabel }}</span>
        <span :class="['text-[0.8125rem] leading-[1.45]', 'text-muted-foreground']">{{ labels.hint }}</span>
      </div>

      <div
        v-for="group in groups"
        :key="group.id"
        :class="[
          // The entrance animation finds groups by this class.
          'rc-cmap-group',
          groupToneClass(group),
          'flex flex-col gap-3',
          'p-3.5',
          'rounded-[0.875rem]',
          // Three distinct levels: a faint neutral panel, a lighter resting chip, an accent open chip.
          group.proposed
            ? '[background:repeating-linear-gradient(-45deg,hsl(var(--muted)/0.4)_0_10px,hsl(var(--muted)/0.22)_10px_20px)]'
            : 'bg-muted/45',
          group.terms.length >= WIDE_GROUP_TERMS ? 'col-span-2 max-[520px]:col-auto' : '',
        ]"
      >
        <a
          :class="[
            'group/head',
            'flex items-center gap-2.5',
            'rounded-lg',
            'text-foreground no-underline',
            'focus-visible:[outline:2px_solid_var(--rc-tone)] focus-visible:outline-offset-3',
          ]"
          :href="href(group.anchor)"
        >
          <span
            :class="[
              'inline-flex flex-none items-center justify-center',
              'size-8',
              'rounded-lg',
              'bg-[color-mix(in_srgb,var(--rc-tone)_16%,transparent)]',
              'text-[1rem]',
              'text-[var(--rc-tone-text)]',
            ]"
            aria-hidden="true"
          ><span :class="group.icon" /></span>
          <span
            :class="[
              'flex-1 min-w-0',
              'font-semibold text-[0.9375rem]',
              'group-hover/head:text-[var(--rc-tone-text)]',
            ]"
          >{{ group.title }}</span>
          <span v-if="group.proposed" :class="badgeClasses">{{ labels.proposed }}</span>
          <span
            :class="[
              'flex-none',
              'min-w-6 px-1.5',
              'rounded-full',
              'bg-background/80',
              'text-[0.75rem] font-semibold leading-6 text-center',
              '[font-variant-numeric:tabular-nums]',
              'text-muted-foreground',
            ]"
            :aria-label="formatLabel(labels.count, { count: group.terms.length })"
          >
            {{ group.terms.length }}
          </span>
        </a>

        <ul :class="['flex flex-wrap gap-1.5', '!m-0 p-0', 'list-none']">
          <li v-for="term in group.terms" :key="term.name" :class="[termToneClass(term.name), '!m-0']">
            <DetailPopover :title="term.name" :close-label="labels.close" :trigger-class="chipClasses">
              <template #trigger>
                <span :class="[chipIcon(term), 'text-[0.875rem]', 'text-[var(--rc-tone-text)]']" aria-hidden="true" />
                {{ term.name }}
              </template>

              <template #header>
                <span :class="[chipIcon(term), 'flex-none', 'text-[1rem]', 'text-[var(--rc-tone-text)]']" aria-hidden="true" />
                <span>{{ term.name }}</span>
                <span v-if="group.proposed" :class="badgeClasses">{{ labels.proposed }}</span>
              </template>

              <template #default="{ close }">
                <p :class="['m-0', '!text-muted-foreground']">
                  {{ term.summary }}
                </p>
                <div
                  :class="[
                    'flex flex-wrap gap-y-1 gap-x-3.5',
                    'mt-3 pt-2.5',
                    'border-t border-border',
                    '[&_a]:inline-flex [&_a]:items-center [&_a]:gap-[0.3125rem]',
                    '[&_a]:font-medium',
                    '[&_a]:text-[hsl(var(--rc-accent-text))]',
                    '[&_a]:no-underline [&_a:hover]:underline',
                  ]"
                >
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

<!--
  NOTICE: the chip states stay in CSS. They must outrank the shared `.rc-cmap-chip:hover`
  outline in `theme/rc.css`, and their order matters (open after hover, focus after open),
  which utilities of equal specificity cannot promise. The chip is DetailPopover's button,
  hence `:deep`.
-->
<style scoped>
/*
 * REVIEW: Vue compiles `:global(.dark) <anything>` to a bare `.dark` rule, so the `.dark`
 * rules below never reach the chip: they set the background of `<html class="dark">`, where
 * `--rc-tone` is unset (the last one wins and leaves it transparent). In dark mode the chips
 * keep their light backgrounds. Kept as they are for visual parity; writing them as
 * `.dark .rc-... ` changes the dark look and the page background.
 */
.rc-cmap :deep(.rc-cmap-chip:hover) {
  background: color-mix(in srgb, var(--rc-tone) 10%, hsl(var(--background)));
  outline-color: color-mix(in srgb, var(--rc-tone) 50%, transparent);
  outline-offset: 2px;
  color: hsl(var(--foreground));
}

:global(.dark) .rc-cmap :deep(.rc-cmap-chip:hover) {
  background: color-mix(in srgb, var(--rc-tone) 16%, transparent);
}

/* The open chip: a stronger tint, a 2px outline offset by 2px, and text in the tone. */
.rc-cmap :deep(.rc-cmap-chip[data-state='open']) {
  background: color-mix(in srgb, var(--rc-tone) 16%, hsl(var(--background)));
  outline: 2px solid color-mix(in srgb, var(--rc-tone) 75%, transparent);
  outline-offset: 2px;
  color: var(--rc-tone-text);
}

:global(.dark) .rc-cmap :deep(.rc-cmap-chip[data-state='open']) {
  background: color-mix(in srgb, var(--rc-tone) 24%, transparent);
}

.rc-cmap :deep(.rc-cmap-chip:focus-visible) {
  outline: 2px solid var(--rc-tone);
  outline-offset: 2px;
}
</style>
