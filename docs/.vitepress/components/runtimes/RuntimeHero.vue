<script setup lang="ts">
import type { RuntimePage } from '../deploy/plan'
import type { RuntimeLogoName } from '../logos/RuntimeLogo.vue'
import type { Mark, MarkItem } from '../shared/marks'
import type { CapabilityRowId } from './capabilities'

import { computed } from 'vue'

import RuntimeLogo from '../logos/RuntimeLogo.vue'
import MarkList from '../shared/MarkList.vue'
import { segments } from '../shared/marks'
import { capabilityCells } from './capabilities'

/**
 * One line of the summary. `id` names a row of the matrix on "Choose a Runtime", and the
 * mark comes from that row in `capabilities.ts`, so the runtime page and the matrix agree.
 * `mark` overrides it only where the line names a requirement instead of the row's verdict,
 * such as "Needs `/dev/kvm`" for the "No `/dev/kvm`" row.
 */
export interface RuntimeHeroItem {
  id: CapabilityRowId
  /** Words in backticks render as code. */
  text: string
  mark?: Mark
}

/**
 * The block at the top of a runtime page: the runtime's mark, what kind of runtime it is,
 * its maturity, the RuntimeClass names it matches, and checked, closed, and caution lines a
 * reader can compare across runtime pages.
 */
const props = defineProps<{
  logo: RuntimeLogoName
  runtime: RuntimePage
  /** What kind of runtime it is, such as "User-space kernel". */
  kind: string
  badges?: string[]
  /** The RuntimeClass names the preset matches, after `runtimeClassLabel`. Backticks render as code. */
  runtimeClass?: string
  runtimeClassLabel?: string
  items: RuntimeHeroItem[]
  /** Screen reader words of the marks, such as "Supported:". */
  labels?: Partial<Record<Mark, string>>
}>()

const lines = computed<MarkItem[]>(() => props.items.map((item) => {
  const mark = capabilityCells[item.id][props.runtime].mark
  return { mark: item.mark ?? (mark === 'none' ? 'unknown' : mark), text: item.text }
}))
</script>

<template>
  <div class="rc-runtime-hero not-prose">
    <div class="rc-runtime-hero-head">
      <span class="rc-runtime-hero-mark">
        <RuntimeLogo :name="logo" :size="44" />
      </span>
      <span class="rc-runtime-hero-text">
        <span class="rc-runtime-hero-kind">
          {{ kind }}
          <span v-for="badge in badges" :key="badge" class="rc-runtime-hero-badge">{{ badge }}</span>
        </span>
        <span v-if="runtimeClass" class="rc-runtime-hero-class">
          <span v-if="runtimeClassLabel">{{ runtimeClassLabel }}</span>
          <component :is="segment.code ? 'code' : 'span'" v-for="(segment, index) in segments(runtimeClass)" :key="index">{{ segment.part }}</component>
        </span>
      </span>
    </div>
    <MarkList class="rc-runtime-hero-items" :items="lines" :labels="labels" columns="15rem" />
  </div>
</template>

<style scoped>
.rc-runtime-hero {
  display: flex;
  flex-direction: column;
  gap: 1rem;
  margin: 1.25rem 0 1.75rem;
  padding: 1.125rem 1.25rem;
  border-radius: 1.125rem;
  background: hsl(var(--secondary) / 0.85);
}

.rc-runtime-hero-head {
  display: flex;
  align-items: center;
  gap: 0.875rem;
}

.rc-runtime-hero-mark {
  display: inline-flex;
  flex: none;
  align-items: center;
  justify-content: center;
  width: 3.5rem;
  height: 3.5rem;
  border-radius: 0.875rem;
  background: hsl(var(--background) / 0.85);
}

.rc-runtime-hero-text {
  display: flex;
  flex-direction: column;
  gap: 0.25rem;
  min-width: 0;
}

.rc-runtime-hero-kind {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.375rem;
  font-size: 0.9375rem;
  font-weight: 600;
  color: hsl(var(--foreground));
}

.rc-runtime-hero-badge {
  padding: 0.0625rem 0.5rem;
  border-radius: 999px;
  background: hsl(var(--rc-accent) / 0.12);
  font-size: 0.75rem;
  font-weight: 500;
  color: hsl(var(--rc-accent-text));
}

.rc-runtime-hero-class {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 0.25rem 0.375rem;
  font-size: 0.8125rem;
  line-height: 1.5;
  color: hsl(var(--muted-foreground));
}

.rc-runtime-hero-items {
  padding-top: 0.875rem;
  border-top: 1px solid hsl(var(--border) / 0.7);
}

.rc-runtime-hero code {
  font-size: 0.75rem;
}
</style>

<style>
/* Unscoped: dark mode is a class on `<html>`. */
.dark .rc-runtime-hero {
  background: hsl(var(--secondary) / 0.55);
}
</style>
