<script setup lang="ts">
import type { LoopStep } from './types'

/*
 * A compact numbered pipeline: one tile per step, read left to right and wrapping on
 * narrow screens. The numbers come from the list order, so steps renumber themselves.
 */
defineProps<{
  steps: LoopStep[]
  /** Accessible name of the list. */
  label?: string
}>()
</script>

<!--
  NOTICE: `!` marks the utilities that must beat the `.docs-article` rules for lists,
  paragraphs, and inline code in `theme/rc.css`, which have the same or higher specificity
  and load after UnoCSS.
-->
<template>
  <ol
    :class="[
      'not-prose',
      'grid grid-cols-[repeat(auto-fit,minmax(10.5rem,1fr))] gap-3',
      '!mt-6 !mb-8',
      'p-0',
      'list-none',
    ]"
    :aria-label="label"
  >
    <li
      v-for="(step, index) in steps"
      :key="step.title"
      :class="[
        'relative',
        'flex flex-col gap-1.5',
        '!m-0',
        'pt-3.5 px-3.5 pb-4',
        'rounded-[0.875rem]',
        // No border: a soft surface like `Card.vue`, with the accent tint on hover.
        'bg-secondary/85 dark:[&:not(:hover)]:bg-secondary/55',
        'hover:bg-[hsl(var(--rc-accent)/0.08)]',
        '[transition:background-color_0.2s_ease]',
        'motion-reduce:transition-none',
      ]"
    >
      <div :class="['flex items-center justify-between', 'mb-1']">
        <span
          :class="[
            'inline-flex items-center justify-center',
            'size-6',
            'rounded-full',
            'bg-[hsl(var(--rc-accent)/0.14)]',
            'text-[hsl(var(--rc-accent-text))]',
            'text-[0.75rem] font-bold',
            '[font-variant-numeric:tabular-nums]',
          ]"
        >{{ index + 1 }}</span>
        <span :class="[step.icon, 'size-5', 'text-[hsl(var(--rc-accent-text))]']" aria-hidden="true" />
      </div>
      <div :class="['font-semibold text-[0.9375rem]', 'text-foreground']">
        {{ step.title }}
      </div>
      <code
        v-if="step.command"
        :class="[
          'self-start',
          'max-w-full',
          '!py-0.5 !px-1.5',
          '!border-0',
          '!rounded-md',
          '!bg-[hsl(var(--rc-accent)/0.08)]',
          '!text-[hsl(var(--rc-accent-text))]',
          '!text-[0.75rem]',
          '[overflow-wrap:anywhere]',
        ]"
      >{{ step.command }}</code>
      <p
        v-if="step.desc"
        :class="[
          '!m-0',
          'text-[0.8125rem] leading-[1.5]',
          '!text-muted-foreground',
        ]"
      >
        {{ step.desc }}
      </p>
    </li>
  </ol>
</template>
