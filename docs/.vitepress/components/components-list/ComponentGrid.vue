<script setup lang="ts">
import type { ComponentGridLabels, ComponentGroup } from './types'

import { onBeforeUnmount, onMounted, ref } from 'vue'

import DetailPopover from '../shared/DetailPopover.vue'
import { MEDIA_DESKTOP } from '../shared/useMediaQuery'
import ComponentDetails from './ComponentDetails.vue'
import ComponentTitle from './ComponentTitle.vue'
import { componentTitle, groupTones, itemAnchor, itemToneClass, splitCode } from './types'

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

function toneOf(index: number) {
  return groupTones[index % groupTones.length]
}

// The title of the open card, keyed by title because only glossary terms have an anchor.
const titleByAnchor = new Map(props.groups.flatMap(group => group.items.map(item => [itemAnchor(item), componentTitle(item)] as const)))
const openCard = ref<string>()

function openTarget() {
  const id = decodeURIComponent(location.hash.slice(1))
  const title = titleByAnchor.get(id)
  if (!id || !title)
    return
  // NOTICE: below `md` the details open in a drawer that would cover the page the reader
  // jumped to, so small screens only scroll to the card and outline it (`:target`).
  if (window.matchMedia(MEDIA_DESKTOP).matches)
    openCard.value = title
}

function setOpen(title: string, value: boolean) {
  if (value)
    openCard.value = title
  else if (openCard.value === title)
    openCard.value = undefined
}

onMounted(() => {
  // Wait for the router to finish its own scroll to the hash, so the popover anchors to the
  // card where it ends up.
  setTimeout(openTarget, 300)
  window.addEventListener('hashchange', openTarget)
})

onBeforeUnmount(() => window.removeEventListener('hashchange', openTarget))
</script>

<template>
  <div class="rc-cl not-prose">
    <section
      v-for="(group, groupIndex) in groups"
      :id="`grid-${group.id}`"
      :key="group.id"
      class="rc-cl-group"
      :class="`rc-cl-tone-${toneOf(groupIndex)}`"
    >
      <header class="rc-cl-group-head">
        <span class="rc-cl-group-icon" aria-hidden="true"><span :class="group.icon" /></span>
        <span class="rc-cl-group-title">{{ group.title }}</span>
        <span class="rc-cl-group-hint"><component :is="segment.code ? 'code' : 'span'" v-for="(segment, index) in splitCode(group.hint)" :key="index">{{ segment.part }}</component></span>
      </header>

      <div class="rc-cl-grid">
        <div
          v-for="item in group.items"
          :id="itemAnchor(item)"
          :key="componentTitle(item)"
          class="rc-cl-slot"
          :class="itemToneClass(item, groupIndex)"
        >
          <DetailPopover
            :open="openCard === componentTitle(item)"
            :title="componentTitle(item)"
            :close-label="labels.close"
            trigger-class="rc-cl-card"
            width="24rem"
            @update:open="value => setOpen(componentTitle(item), value)"
          >
            <template #trigger>
              <span class="rc-cl-card-head">
                <span class="sr-only">{{ labels.open }} </span>
                <ComponentTitle class="rc-cl-card-name" :item="item" :tone-class="itemToneClass(item, groupIndex)" with-icon />
                <span class="rc-cl-card-more i-lucide-chevron-right" aria-hidden="true" />
              </span>
              <span class="rc-cl-card-role">
                <component :is="segment.code ? 'code' : 'span'" v-for="(segment, index) in splitCode(item.role)" :key="index">{{ segment.part }}</component>
              </span>
              <span class="rc-cl-card-tag" :data-kind="item.kind">
                <span class="rc-cl-card-kind">{{ labels.kinds[item.kind] }}</span>
                <code class="rc-cl-card-path">{{ item.path }}</code>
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

<style scoped>
.rc-cl {
  display: flex;
  flex-direction: column;
  gap: 1.5rem;
  margin: 1.5rem 0 2rem;
}

.rc-cl-group {
  padding: 0.875rem;
  border-radius: 1.125rem;
  /* Three distinct levels: a faint neutral panel, a lighter resting card, an accent open card. */
  background: hsl(var(--muted) / 0.45);
  scroll-margin-top: 5rem;
}

.rc-cl-group-head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.5rem 0.625rem;
  margin: 0 0.25rem 0.875rem;
}

.rc-cl-group-icon {
  display: inline-flex;
  font-size: 1rem;
  color: var(--rc-tone-text);
}

.rc-cl-group-title {
  font-weight: 600;
  font-size: 0.875rem;
  color: hsl(var(--foreground));
}

.rc-cl-group-hint {
  font-size: 0.8125rem;
  color: hsl(var(--muted-foreground));
}

.rc-cl-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(min(100%, 14.5rem), 1fr));
  gap: 0.75rem;
}

/* The slot holds a card's tone and anchor; it clears the sticky nav bar when jumped to. */
.rc-cl-slot {
  display: flex;
  scroll-margin-top: 6rem;
}

/*
 * NOTICE: the card has no hover transform. A lift on hover moved the card away from a
 * pointer resting on its edge, which then left and re-entered it in a loop.
 */
.rc-cl-grid :deep(.rc-cl-card) {
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
  width: 100%;
  padding: 0.9375rem 1rem 1rem;
  border-radius: 0.875rem;
  background: hsl(var(--background));
  color: inherit;
  font: inherit;
  text-align: left;
  cursor: pointer;
  transition: background-color 0.2s ease, var(--rc-outline-transition);
}

:global(.dark) .rc-cl-grid :deep(.rc-cl-card) {
  background: hsl(var(--foreground) / 0.06);
}

.rc-cl-grid :deep(.rc-cl-card:hover) {
  background: color-mix(in srgb, var(--rc-tone) 7%, hsl(var(--background)));
  outline: 2px solid color-mix(in srgb, var(--rc-tone) 50%, transparent);
  outline-offset: 2px;
}

:global(.dark) .rc-cl-grid :deep(.rc-cl-card:hover) {
  background: color-mix(in srgb, var(--rc-tone) 14%, transparent);
}

/*
 * The open card takes its group's tone: a stronger tint, a title in the tone, and a 2px
 * outline offset by 2px. Shadows are kept for floating surfaces (popovers, tooltips, drawers).
 */
.rc-cl-grid :deep(.rc-cl-card[data-state='open']) {
  background: color-mix(in srgb, var(--rc-tone) 12%, hsl(var(--background)));
  outline: 2px solid var(--rc-tone);
  outline-offset: 2px;
}

:global(.dark) .rc-cl-grid :deep(.rc-cl-card[data-state='open']) {
  background: color-mix(in srgb, var(--rc-tone) 22%, transparent);
}

.rc-cl-grid :deep(.rc-cl-card[data-state='open']) .rc-cl-card-name {
  color: var(--rc-tone-text);
}

.rc-cl-slot:target :deep(.rc-cl-card) {
  outline: 2px solid var(--rc-tone);
  outline-offset: 2px;
}

.rc-cl-grid :deep(.rc-cl-card:focus-visible) {
  outline: 2px solid var(--rc-tone);
  outline-offset: 2px;
}

.rc-cl-card-head {
  display: flex;
  align-items: center;
  gap: 0.625rem;
}

.rc-cl-card-name {
  flex: 1;
  font-weight: 600;
  font-size: 0.9375rem;
  line-height: 1.3;
  color: hsl(var(--foreground));
}

.rc-cl-card-more {
  flex: none;
  font-size: 1rem;
  color: hsl(var(--muted-foreground));
  transition: transform 0.2s ease, color 0.2s ease;
}

.rc-cl-grid :deep(.rc-cl-card:hover) .rc-cl-card-more {
  color: var(--rc-tone-text);
}

.rc-cl-grid :deep(.rc-cl-card[data-state='open']) .rc-cl-card-more {
  color: var(--rc-tone-text);
}

.rc-cl-grid :deep(.rc-cl-card[data-state='open']) .rc-cl-card-more {
  transform: translateX(2px);
}

.rc-cl-card-role {
  flex: 1;
  font-size: 0.8125rem;
  line-height: 1.5;
  color: hsl(var(--foreground) / 0.8);
}

.rc-cl-card-tag {
  display: inline-flex;
  align-items: center;
  gap: 0.375rem;
  min-width: 0;
  max-width: 100%;
}

.rc-cl-card-kind {
  flex: none;
  padding: 0 0.4375rem;
  border-radius: 999px;
  background: hsl(var(--muted));
  color: hsl(var(--muted-foreground));
  font-size: 0.6875rem;
  font-weight: 600;
  line-height: 1.25rem;
}

.rc-cl-card-tag[data-kind='binary'] .rc-cl-card-kind {
  background: color-mix(in srgb, var(--rc-tone) 16%, transparent);
  color: var(--rc-tone-text);
}

.rc-cl-card-path {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: 0.71875rem;
  color: hsl(var(--muted-foreground));
}

.rc-cl code {
  border: 0;
  font-size: 0.75rem;
}

.sr-only {
  position: absolute;
  width: 1px;
  height: 1px;
  overflow: hidden;
  clip: rect(0 0 0 0);
  white-space: nowrap;
}

@media (prefers-reduced-motion: reduce) {
  .rc-cl-grid :deep(.rc-cl-card),
  .rc-cl-card-more {
    transition: none;
  }
}
</style>
