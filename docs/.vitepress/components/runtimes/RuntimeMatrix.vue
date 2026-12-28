<script setup lang="ts">
import type { RuntimePage } from '../deploy/plan'
import type { RuntimeLogoName } from '../logos/RuntimeLogo.vue'
import type { CapabilityMark, CapabilityRowId } from './capabilities'

import { useData } from 'vitepress'

import RuntimeLogo from '../logos/RuntimeLogo.vue'
import DetailPopover from '../shared/DetailPopover.vue'
import MarkIcon from '../shared/MarkIcon.vue'
import { resolveLink } from '../shared/resolveLink'
import { capabilityCells, runtimeOrder } from './capabilities'

/** The words of one runtime column. */
export interface MatrixRuntime {
  title: string
  /** Relative Markdown link of the runtime's page. */
  link: string
}

/** Words a page adds to one cell. Marks and identifiers come from `capabilities.ts`. */
export interface MatrixCellText {
  /** Short text shown in the cell, such as a maturity label. */
  text?: string
  /** A longer explanation, shown in a popover. Words in backticks render as code. */
  note?: string
}

export interface MatrixRow {
  id: CapabilityRowId
  /** Words in backticks render as code. */
  title: string
  /** A very short muted subtitle, only when the title needs it. */
  hint?: string
  /** The guide or source the row comes from. The title links to it. */
  link?: string
  cells?: Partial<Record<RuntimePage, MatrixCellText>>
}

export interface MatrixLabels {
  /** Heading of the first column. */
  capability: string
  close: string
  /** Screen reader words of the marks. */
  marks: Record<Exclude<CapabilityMark, 'none'>, string>
  /** Accessible name of the scrollable table. */
  caption: string
}

defineProps<{
  labels: MatrixLabels
  runtimes: Record<RuntimePage, MatrixRuntime>
  rows: MatrixRow[]
}>()

const logos: Record<RuntimePage, RuntimeLogoName> = {
  runc: 'runc',
  gvisor: 'gvisor',
  kata: 'kata-containers',
  sysbox: 'sysbox',
}

const { page } = useData()

function href(link: string) {
  return resolveLink(link, page.value.relativePath)
}

/** Splits text on backticks so that odd segments render as `<code>`. */
function segments(text: string) {
  return text.split('`').map((part, index) => ({ part, code: index % 2 === 1 }))
}
</script>

<template>
  <div class="rc-matrix not-prose" role="region" :aria-label="labels.caption" tabindex="0">
    <table class="rc-matrix-table">
      <caption class="sr-only">
        {{ labels.caption }}
      </caption>
      <thead>
        <tr>
          <th scope="col" class="rc-matrix-corner">
            {{ labels.capability }}
          </th>
          <th v-for="runtime in runtimeOrder" :key="runtime" scope="col" class="rc-matrix-runtime">
            <a :href="href(runtimes[runtime].link)" class="rc-matrix-runtime-link">
              <RuntimeLogo :name="logos[runtime]" :size="28" aria-hidden="true" />
              <span>{{ runtimes[runtime].title }}</span>
            </a>
          </th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="item in rows" :key="item.id">
          <th scope="row" class="rc-matrix-row">
            <component :is="item.link ? 'a' : 'span'" :href="item.link ? href(item.link) : undefined" class="rc-matrix-row-title">
              <component :is="segment.code ? 'code' : 'span'" v-for="(segment, index) in segments(item.title)" :key="index">{{ segment.part }}</component>
            </component>
            <span v-if="item.hint" class="rc-matrix-row-hint">
              <component :is="segment.code ? 'code' : 'span'" v-for="(segment, index) in segments(item.hint)" :key="index">{{ segment.part }}</component>
            </span>
          </th>
          <td v-for="runtime in runtimeOrder" :key="runtime" class="rc-matrix-cell">
            <DetailPopover
              v-if="item.cells?.[runtime]?.note"
              :title="`${runtimes[runtime].title}: ${item.title.split('`').join('')}`"
              :close-label="labels.close"
              trigger-class="rc-matrix-value is-button"
              width="20rem"
            >
              <template #trigger>
                <MarkIcon v-if="capabilityCells[item.id][runtime].mark !== 'none'" :mark="capabilityCells[item.id][runtime].mark as Exclude<CapabilityMark, 'none'>" :label="labels.marks[capabilityCells[item.id][runtime].mark as Exclude<CapabilityMark, 'none'>]" />
                <span class="rc-matrix-text">
                  <code v-if="capabilityCells[item.id][runtime].code">{{ capabilityCells[item.id][runtime].code }}</code>
                  <span v-if="item.cells?.[runtime]?.text">{{ item.cells?.[runtime]?.text }}</span>
                </span>
                <span class="rc-matrix-more i-lucide-info" aria-hidden="true" />
              </template>
              <p class="rc-matrix-note">
                <component :is="segment.code ? 'code' : 'span'" v-for="(segment, index) in segments(item.cells?.[runtime]?.note ?? '')" :key="index">{{ segment.part }}</component>
              </p>
            </DetailPopover>
            <span v-else class="rc-matrix-value">
              <MarkIcon v-if="capabilityCells[item.id][runtime].mark !== 'none'" :mark="capabilityCells[item.id][runtime].mark as Exclude<CapabilityMark, 'none'>" :label="labels.marks[capabilityCells[item.id][runtime].mark as Exclude<CapabilityMark, 'none'>]" />
              <span class="rc-matrix-text">
                <code v-if="capabilityCells[item.id][runtime].code">{{ capabilityCells[item.id][runtime].code }}</code>
                <span v-if="item.cells?.[runtime]?.text">{{ item.cells?.[runtime]?.text }}</span>
                <span v-if="capabilityCells[item.id][runtime].mark === 'none' && !capabilityCells[item.id][runtime].code && !item.cells?.[runtime]?.text" class="rc-matrix-empty">–</span>
              </span>
            </span>
          </td>
        </tr>
      </tbody>
    </table>
  </div>
</template>

<style scoped>
/*
 * One soft surface like `Card.vue`, no borders: rows are separated by a faint tint on every
 * other row, and the first column stays in view when a narrow screen scrolls sideways.
 */
.rc-matrix {
  margin: 1.5rem 0 2rem;
  overflow-x: auto;
  border-radius: 1rem;
  background: hsl(var(--secondary) / 0.85);
  outline: none;
}

.rc-matrix:focus-visible {
  outline: 2px solid hsl(var(--rc-accent));
  outline-offset: 2px;
}

.sr-only {
  position: absolute;
  width: 1px;
  height: 1px;
  margin: -1px;
  padding: 0;
  overflow: hidden;
  clip: rect(0, 0, 0, 0);
  white-space: nowrap;
  border: 0;
}

.rc-matrix-table {
  /* Override the theme's prose table box (block display, margins, border, radius). */
  display: table;
  width: 100%;
  margin: 0;
  border: 0;
  border-radius: 0;
  overflow: visible;
  min-width: 38rem;
  border-collapse: separate;
  border-spacing: 0;
  font-size: 0.8125rem;
}

.rc-matrix-table th,
.rc-matrix-table td {
  /* The theme's prose tables set cell borders, a minimum width, and a header tint. */
  min-width: 0;
  padding: 0.4375rem 0.4375rem;
  border: 0;
  background: transparent;
  text-align: left;
  vertical-align: middle;
}

.rc-matrix-table tbody tr:nth-child(odd) > * {
  background: hsl(var(--background) / 0.45);
}

/* The sticky column needs an opaque background, so scrolled cells do not show through it. */
.rc-matrix-table tbody tr:nth-child(odd) > .rc-matrix-row {
  background: linear-gradient(hsl(var(--background) / 0.45), hsl(var(--background) / 0.45)), hsl(var(--secondary));
}

.rc-matrix-table .rc-matrix-corner,
.rc-matrix-table .rc-matrix-row {
  position: sticky;
  left: 0;
  z-index: 1;
  width: 8rem;
  min-width: 8rem;
  background: hsl(var(--secondary));
}

.rc-matrix-corner {
  font-size: 0.75rem;
  font-weight: 600;
  color: hsl(var(--muted-foreground));
}

.rc-matrix-runtime-link {
  display: inline-flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 0.375rem;
  padding: 0.25rem 0;
  font-size: 0.875rem;
  font-weight: 600;
  color: hsl(var(--foreground));
  text-decoration: none;
  transition: color 0.2s ease;
}

.rc-matrix-runtime-link:hover {
  color: hsl(var(--rc-accent-text));
}

.rc-matrix-row {
  font-weight: 400;
}

.rc-matrix-row-title {
  display: block;
  font-weight: 600;
  color: hsl(var(--foreground));
  text-decoration: none;
}

a.rc-matrix-row-title {
  transition: color 0.2s ease;
}

a.rc-matrix-row-title:hover {
  color: hsl(var(--rc-accent-text));
  text-decoration: underline;
  text-decoration-color: hsl(var(--rc-accent) / 0.5);
  text-underline-offset: 0.2em;
}

a.rc-matrix-row-title:focus-visible {
  outline: 2px solid hsl(var(--rc-accent));
  outline-offset: 2px;
  border-radius: 0.25rem;
}

.rc-matrix-row-hint {
  display: block;
  font-size: 0.6875rem;
  line-height: 1.35;
  color: hsl(var(--muted-foreground));
}

.rc-matrix-cell {
  white-space: nowrap;
}

.rc-matrix-value {
  display: inline-flex;
  align-items: center;
  gap: 0.3125rem;
  max-width: 100%;
  color: hsl(var(--foreground) / 0.85);
}

:deep(.rc-matrix-value.is-button) {
  /* The button belongs to DetailPopover, so the scoped `.rc-matrix-value` rule misses it. */
  display: inline-flex;
  align-items: center;
  gap: 0.25rem;
  color: hsl(var(--foreground) / 0.85);
  white-space: nowrap;
  padding: 0.25rem 0.5rem 0.25rem 0.375rem;
  margin: -0.25rem -0.5rem -0.25rem -0.375rem;
  border: 0;
  border-radius: 0.5rem;
  background: transparent;
  font: inherit;
  text-align: left;
  cursor: pointer;
  transition: background-color 0.2s ease;
}

:deep(.rc-matrix-value.is-button:hover),
:deep(.rc-matrix-value.is-button[data-state='open']) {
  background: hsl(var(--rc-accent) / 0.1);
}

:deep(.rc-matrix-value.is-button:focus-visible) {
  outline: 2px solid hsl(var(--rc-accent));
  outline-offset: 1px;
}

.rc-matrix-text {
  display: inline-flex;
  flex-wrap: nowrap;
  align-items: center;
  gap: 0.25rem;
  min-width: 0;
  line-height: 1.4;
}

.rc-matrix code {
  padding: 0.0625rem 0.3125rem;
  letter-spacing: -0.01em;
  border: 0;
  border-radius: 0.3125rem;
  background: hsl(var(--background) / 0.8);
  font-size: 0.6875rem;
}

.rc-matrix-empty {
  color: hsl(var(--muted-foreground) / 0.7);
}

.rc-matrix-more {
  flex: none;
  width: 0.6875rem;
  height: 0.6875rem;
  margin-left: -0.0625rem;
  font-size: 0.6875rem;
  color: hsl(var(--rc-accent-text) / 0.8);
}

.rc-matrix-note {
  margin: 0;
  font-size: 0.8125rem;
  line-height: 1.55;
}

@media (prefers-reduced-motion: reduce) {
  .rc-matrix-runtime-link,
  a.rc-matrix-row-title,
  :deep(.rc-matrix-value.is-button) {
    transition: none;
  }
}
</style>

<style>
/* Unscoped: dark mode is a class on `<html>`. */
.dark .rc-matrix {
  background: hsl(var(--secondary) / 0.55);
}

.dark .rc-matrix .rc-matrix-corner,
.dark .rc-matrix .rc-matrix-row {
  background: hsl(var(--secondary));
}

.dark .rc-matrix tbody tr:nth-child(odd) > .rc-matrix-row {
  background: linear-gradient(hsl(var(--background) / 0.45), hsl(var(--background) / 0.45)), hsl(var(--secondary));
}
</style>
