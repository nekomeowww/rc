<script setup lang="ts">
import type { RuntimePage } from '../deploy/plan'
import type { CapabilityMark, CapabilityRowId } from './capabilities'

import { useLinkResolver } from '../../composables/use-page-link'
import { runtimeLogos } from '../deploy/plan'
import RuntimeLogo from '../logos/RuntimeLogo.vue'
import DetailPopover from '../shared/DetailPopover.vue'
import { segments } from '../shared/marks'
import MarkIcon from '../shared/MarkIcon.vue'
import { capabilityCells, capabilityMark, runtimeOrder } from './capabilities'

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

const href = useLinkResolver()

// NOTICE: `!` because `.docs-article :not(pre) > code` in `theme/rc.css` outranks one class.
// Every code word in the matrix and its in-place popovers is a small raised chip.
const code = [
  '[&_code]:px-[0.3125rem]!',
  '[&_code]:py-[0.0625rem]!',
  '[&_code]:tracking-[-0.01em]!',
  '[&_code]:border-0!',
  '[&_code]:rounded-[0.3125rem]!',
  '[&_code]:bg-[hsl(var(--background)/0.8)]!',
  '[&_code]:text-[0.6875rem]!',
]

const focusRing = [
  'focus-visible:outline-2',
  'focus-visible:outline-solid',
  'focus-visible:outline-[hsl(var(--rc-accent))]',
]

const colorTransition = ['transition-[color]', 'duration-200', 'ease-[ease]', 'motion-reduce:transition-none']

// The button belongs to DetailPopover; it sits flush with the plain cells and takes a tint
// on hover and while its popover is open.
const triggerClass = [
  'inline-flex',
  'items-center',
  'gap-1',
  'text-[hsl(var(--foreground)/0.85)]',
  'whitespace-nowrap',
  'py-1',
  'pl-[0.375rem]',
  'pr-2',
  '-my-1',
  '-ml-[0.375rem]',
  '-mr-2',
  'border-0',
  'rounded-[0.5rem]',
  'bg-transparent',
  'hover:bg-[hsl(var(--rc-accent)/0.1)]',
  'data-[state=open]:bg-[hsl(var(--rc-accent)/0.1)]',
  '[font:inherit]',
  'text-left',
  'cursor-pointer',
  'transition-[background-color]',
  'duration-200',
  'ease-[ease]',
  'motion-reduce:transition-none',
  ...focusRing,
  // `!` beats the keyboard focus outline of the theme, which offsets by 2px.
  'focus-visible:outline-offset-1!',
]

const cellText = ['inline-flex', 'flex-nowrap', 'items-center', 'gap-1', 'min-w-0', 'leading-[1.4]']

/** The mark of a cell and the screen reader words for it, or undefined for a value row. */
function cellMark(row: CapabilityRowId, runtime: RuntimePage, labels: MatrixLabels) {
  const mark = capabilityMark(row, runtime)
  return mark && { mark, label: labels.marks[mark] }
}
</script>

<!--
  One soft surface like `Card.vue`, no borders: rows are separated by a faint tint on every
  other row, and the first column stays in view when a narrow screen scrolls sideways.
-->
<template>
  <div
    :class="[
      'not-prose',
      'mt-6',
      'mb-8',
      'overflow-x-auto',
      'rounded-[1rem]',
      'bg-[hsl(var(--secondary)/0.85)]',
      'dark:bg-[hsl(var(--secondary)/0.55)]',
      '[outline:none]',
      ...focusRing,
      'focus-visible:outline-offset-2',
      ...code,
    ]"
    role="region"
    :aria-label="labels.caption"
    tabindex="0"
  >
    <table class="rc-matrix-table">
      <caption class="sr-only">
        {{ labels.caption }}
      </caption>
      <thead>
        <tr>
          <th scope="col" class="rc-matrix-sticky rc-matrix-corner">
            {{ labels.capability }}
          </th>
          <th v-for="runtime in runtimeOrder" :key="runtime" scope="col">
            <a
              :href="href(runtimes[runtime].link)"
              :class="[
                'inline-flex',
                'flex-col',
                'items-start',
                'gap-[0.375rem]',
                'py-1',
                'text-[0.875rem]',
                'font-semibold',
                'text-[hsl(var(--foreground))]',
                'no-underline',
                'hover:text-[hsl(var(--rc-accent-text))]',
                ...colorTransition,
              ]"
            >
              <RuntimeLogo :name="runtimeLogos[runtime]" :size="28" aria-hidden="true" />
              <span>{{ runtimes[runtime].title }}</span>
            </a>
          </th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="item in rows" :key="item.id">
          <th scope="row" :class="['rc-matrix-sticky', 'font-normal']">
            <component
              :is="item.link ? 'a' : 'span'"
              :href="item.link ? href(item.link) : undefined"
              :class="[
                'block',
                'font-semibold',
                'text-[hsl(var(--foreground))]',
                'no-underline',
                ...item.link
                  ? [
                    ...colorTransition,
                    'hover:text-[hsl(var(--rc-accent-text))]',
                    'hover:underline',
                    'hover:decoration-[hsl(var(--rc-accent)/0.5)]',
                    'hover:underline-offset-[0.2em]',
                    ...focusRing,
                    'focus-visible:outline-offset-2',
                    'focus-visible:rounded-[0.25rem]',
                  ]
                  : [],
              ]"
            >
              <component :is="segment.code ? 'code' : 'span'" v-for="(segment, index) in segments(item.title)" :key="index">{{ segment.part }}</component>
            </component>
            <span v-if="item.hint" :class="['block', 'text-[0.6875rem]', 'leading-[1.35]', 'text-[hsl(var(--muted-foreground))]']">
              <component :is="segment.code ? 'code' : 'span'" v-for="(segment, index) in segments(item.hint)" :key="index">{{ segment.part }}</component>
            </span>
          </th>
          <td v-for="runtime in runtimeOrder" :key="runtime" :class="['whitespace-nowrap']">
            <DetailPopover
              v-if="item.cells?.[runtime]?.note"
              :title="`${runtimes[runtime].title}: ${item.title.split('`').join('')}`"
              :close-label="labels.close"
              :trigger-class="triggerClass"
              width="20rem"
            >
              <template #trigger>
                <MarkIcon v-if="cellMark(item.id, runtime, labels)" v-bind="cellMark(item.id, runtime, labels)!" />
                <span :class="cellText">
                  <code v-if="capabilityCells[item.id][runtime].code">{{ capabilityCells[item.id][runtime].code }}</code>
                  <span v-if="item.cells?.[runtime]?.text">{{ item.cells?.[runtime]?.text }}</span>
                </span>
                <span
                  :class="['i-lucide-info', 'flex-none', 'w-[0.6875rem]', 'h-[0.6875rem]', '-ml-[0.0625rem]', 'text-[0.6875rem]', 'text-[hsl(var(--rc-accent-text)/0.8)]']"
                  aria-hidden="true"
                />
              </template>
              <p :class="['m-0', 'text-[0.8125rem]', 'leading-[1.55]']">
                <component :is="segment.code ? 'code' : 'span'" v-for="(segment, index) in segments(item.cells?.[runtime]?.note ?? '')" :key="index">{{ segment.part }}</component>
              </p>
            </DetailPopover>
            <span v-else :class="['inline-flex', 'items-center', 'gap-[0.3125rem]', 'max-w-full', 'text-[hsl(var(--foreground)/0.85)]']">
              <MarkIcon v-if="cellMark(item.id, runtime, labels)" v-bind="cellMark(item.id, runtime, labels)!" />
              <span :class="cellText">
                <code v-if="capabilityCells[item.id][runtime].code">{{ capabilityCells[item.id][runtime].code }}</code>
                <span v-if="item.cells?.[runtime]?.text">{{ item.cells?.[runtime]?.text }}</span>
                <span v-if="!cellMark(item.id, runtime, labels) && !capabilityCells[item.id][runtime].code && !item.cells?.[runtime]?.text" :class="['text-[hsl(var(--muted-foreground)/0.7)]']">–</span>
              </span>
            </span>
          </td>
        </tr>
      </tbody>
    </table>
  </div>
</template>

<!--
  The table cells stay in CSS: `.docs-article table`, `thead th`, and `tbody td` in
  `theme/rc.css` style every table in an article with element selectors that outrank single
  utilities, and the striping and the sticky first column need structural selectors.
-->
<style scoped>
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
.rc-matrix-table tbody tr:nth-child(odd) > .rc-matrix-sticky {
  background: linear-gradient(hsl(var(--background) / 0.45), hsl(var(--background) / 0.45)), hsl(var(--secondary));
}

.rc-matrix-table .rc-matrix-sticky {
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
</style>
