<script setup lang="ts">
import type { ComponentGridLabels, ComponentGroup } from './types'

import { useEventListener, useTimeoutFn } from '@vueuse/core'
import { ref } from 'vue'

import DetailPopover from '../shared/DetailPopover.vue'
import { useIsDesktop } from '../../composables/use-is-desktop'
import ComponentDetails from './ComponentDetails.vue'
import ComponentTitle from './ComponentTitle.vue'
import { componentTitle, groupToneClass, itemAnchor, itemToneClass, splitCode } from './types'

/*
 * The components of rc as cards, grouped by where they run. Each card opens the
 * component's details in a DetailPopover. Each group has its own tone (`groupTones`); a
 * card whose component is an rc glossary term takes the term's tone instead.
 *
 * A card of a glossary term has the term's id as its anchor, so a term in prose links to
 * `#rc-manager` and lands on the card: the browser scrolls to it, `:target` outlines it, and
 * on desktop the card opens its details.
 */
const props = defineProps<{
  groups: ComponentGroup[]
  labels: ComponentGridLabels
  /** Base URL of repository paths, such as `https://github.com/<org>/<repo>/tree/main`. */
  sourceBase: string
}>()

// The title of the open card, keyed by title because only glossary terms have an anchor.
const titleByAnchor = new Map(props.groups.flatMap(group => group.items.map(item => [itemAnchor(item), componentTitle(item)] as const)))
const openCard = ref<string>()
const isDesktop = useIsDesktop()

function openTarget() {
  const id = decodeURIComponent(location.hash.slice(1))
  const title = titleByAnchor.get(id)
  if (!id || !title)
    return
  // NOTICE: below `md` the details open in a drawer that would cover the page the reader
  // jumped to, so small screens only scroll to the card and outline it (`:target`).
  if (isDesktop.value)
    openCard.value = title
}

function setOpen(title: string, value: boolean) {
  if (value)
    openCard.value = title
  else if (openCard.value === title)
    openCard.value = undefined
}

// Wait for the router to finish its own scroll to the hash, so the popover anchors to the
// card where it ends up. Both start in the browser only, so SSR is unaffected.
useTimeoutFn(openTarget, 300)
useEventListener('hashchange', openTarget)

// Inline code in hints and roles, without the border of the article's inline code rule.
const codeClasses = ['!border-0', '!text-[0.75rem]']

/*
 * NOTICE: the card has no hover transform. A lift on hover moved the card away from a
 * pointer resting on its edge, which then left and re-entered it in a loop.
 *
 * The card keeps the `rc-cl-card` class: `theme/rc.css` gives it the resting outline, and the
 * state rules in `<style>` target it.
 */
const cardClasses = [
  'rc-cl-card',
  'group/card',
  'flex flex-col gap-2',
  'w-full',
  'pt-[0.9375rem] px-4 pb-4',
  'rounded-[0.875rem]',
  'bg-background',
  'text-inherit [font:inherit] text-left',
  'cursor-pointer',
  '[transition:background-color_0.2s_ease,var(--rc-outline-transition)]',
  'motion-reduce:transition-none',
]
</script>

<!--
  NOTICE: `!` marks the utilities that must beat the article's inline `code` rule in
  `theme/rc.css` (`.docs-article :not(pre) > code`), which has a higher specificity.
-->
<template>
  <div :class="['rc-cl', 'not-prose', 'flex flex-col gap-6', 'mt-6 mb-8']">
    <section
      v-for="(group, groupIndex) in groups"
      :id="`grid-${group.id}`"
      :key="group.id"
      :class="[
        groupToneClass(groupIndex),
        'p-3.5',
        'rounded-[1.125rem]',
        // Three distinct levels: a faint neutral panel, a lighter resting card, an accent open card.
        'bg-muted/45',
        'scroll-mt-20',
      ]"
    >
      <header :class="['flex flex-wrap items-center gap-y-2 gap-x-2.5', 'mx-1 mb-3.5']">
        <span :class="['inline-flex', 'text-[1rem]', 'text-[var(--rc-tone-text)]']" aria-hidden="true"><span :class="group.icon" /></span>
        <span :class="['font-semibold text-[0.875rem]', 'text-foreground']">{{ group.title }}</span>
        <span :class="['text-[0.8125rem]', 'text-muted-foreground']"><component :is="segment.code ? 'code' : 'span'" v-for="(segment, index) in splitCode(group.hint)" :key="index" :class="segment.code ? codeClasses : undefined">{{ segment.part }}</component></span>
      </header>

      <div :class="['grid grid-cols-[repeat(auto-fill,minmax(min(100%,14.5rem),1fr))]', 'gap-3']">
        <!-- The slot holds a card's tone and anchor; it clears the sticky nav bar when jumped to. -->
        <div
          v-for="item in group.items"
          :id="itemAnchor(item)"
          :key="componentTitle(item)"
          :class="['rc-cl-slot', itemToneClass(item, groupIndex), 'flex', 'scroll-mt-24']"
        >
          <DetailPopover
            :open="openCard === componentTitle(item)"
            :title="componentTitle(item)"
            :close-label="labels.close"
            :trigger-class="cardClasses"
            width="24rem"
            @update:open="value => setOpen(componentTitle(item), value)"
          >
            <template #trigger>
              <span :class="['flex items-center gap-2.5']">
                <span class="sr-only">{{ labels.open }} </span>
                <ComponentTitle
                  :class="[
                    'flex-1',
                    'font-semibold text-[0.9375rem] leading-[1.3]',
                    'text-foreground group-data-[state=open]/card:text-[var(--rc-tone-text)]',
                  ]"
                  :item="item"
                  :tone-class="itemToneClass(item, groupIndex)"
                  with-icon
                />
                <span
                  :class="[
                    'i-lucide-chevron-right',
                    'flex-none',
                    'text-[1rem]',
                    'text-muted-foreground',
                    'group-hover/card:text-[var(--rc-tone-text)] group-data-[state=open]/card:text-[var(--rc-tone-text)]',
                    'group-data-[state=open]/card:[transform:translateX(2px)]',
                    '[transition:transform_0.2s_ease,color_0.2s_ease]',
                    'motion-reduce:transition-none',
                  ]"
                  aria-hidden="true"
                />
              </span>
              <span :class="['flex-1', 'text-[0.8125rem] leading-[1.5]', 'text-foreground/80']">
                <component :is="segment.code ? 'code' : 'span'" v-for="(segment, index) in splitCode(item.role)" :key="index" :class="segment.code ? codeClasses : undefined">{{ segment.part }}</component>
              </span>
              <span :class="['inline-flex items-center gap-1.5', 'min-w-0 max-w-full']">
                <span
                  :class="[
                    'flex-none',
                    'px-[0.4375rem]',
                    'rounded-full',
                    'text-[0.6875rem] font-semibold leading-5',
                    item.kind === 'binary'
                      ? 'bg-[color-mix(in_srgb,var(--rc-tone)_16%,transparent)] text-[var(--rc-tone-text)]'
                      : 'bg-muted text-muted-foreground',
                  ]"
                >{{ labels.kinds[item.kind] }}</span>
                <code
                  :class="[
                    ...codeClasses,
                    'overflow-hidden text-ellipsis whitespace-nowrap',
                    '!text-muted-foreground',
                  ]"
                >{{ item.path }}</code>
              </span>
            </template>

            <template #header>
              <ComponentTitle :item="item" :tone-class="itemToneClass(item, groupIndex)" with-icon />
            </template>

            <ComponentDetails :item="item" :labels="labels" :source-base="sourceBase" />
          </DetailPopover>
        </div>
      </div>
    </section>
  </div>
</template>

<!--
  NOTICE: the card states stay in CSS: their order matters (open after hover, `:target` and
  focus after open), which utilities of equal specificity cannot promise. Shadows are kept for
  floating surfaces (popovers, tooltips, drawers). The card is DetailPopover's button, hence
  `:deep`.
-->
<style scoped>
/*
 * REVIEW: Vue compiles `:global(.dark) <anything>` to a bare `.dark` rule, so the `.dark`
 * rules below never reach the card: they set the background of `<html class="dark">`, where
 * `--rc-tone` is unset (the last one wins and leaves it transparent). In dark mode the cards
 * keep their light backgrounds. Kept as they are for visual parity; writing them as
 * `.dark .rc-... ` changes the dark look and the page background.
 */
.rc-cl :deep(.rc-cl-card:hover) {
  background: color-mix(in srgb, var(--rc-tone) 7%, hsl(var(--background)));
  outline: 2px solid color-mix(in srgb, var(--rc-tone) 50%, transparent);
  outline-offset: 2px;
}

:global(.dark) .rc-cl :deep(.rc-cl-card:hover) {
  background: color-mix(in srgb, var(--rc-tone) 14%, transparent);
}

/* The open card takes its group's tone: a stronger tint and a 2px outline offset by 2px. */
.rc-cl :deep(.rc-cl-card[data-state='open']) {
  background: color-mix(in srgb, var(--rc-tone) 12%, hsl(var(--background)));
  outline: 2px solid var(--rc-tone);
  outline-offset: 2px;
}

:global(.dark) .rc-cl :deep(.rc-cl-card[data-state='open']) {
  background: color-mix(in srgb, var(--rc-tone) 22%, transparent);
}

.rc-cl-slot:target :deep(.rc-cl-card),
.rc-cl :deep(.rc-cl-card:focus-visible) {
  outline: 2px solid var(--rc-tone);
  outline-offset: 2px;
}
</style>
