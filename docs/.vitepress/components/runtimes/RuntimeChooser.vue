<script setup lang="ts">
import type { RuntimeNoteId, RuntimePage, RuntimeQuestionId } from '../deploy/plan'

import { CheckboxGroupRoot, CheckboxRoot } from 'reka-ui'
import { computed, ref } from 'vue'

import { useLinkResolver } from '../../composables/use-page-link'
import { chooseRuntime, runtimeLogos } from '../deploy/plan'
import RuntimeLogo from '../logos/RuntimeLogo.vue'
import { segments } from '../shared/marks'
import MarkIcon from '../shared/MarkIcon.vue'

/**
 * A short runtime chooser. Each answer is a checkbox, and the recommendation updates as the
 * reader picks. The decision is `chooseRuntime` in `deploy/plan.ts`, which asks the same
 * planner as the Deployment Guide wizard, so the two cannot disagree. The page supplies
 * every word.
 */
export interface ChooserLabels {
  title: string
  hint: string
  recommended: string
  alternatives: string
  reset: string
}

export interface ChooserQuestion {
  id: RuntimeQuestionId
  icon: string
  title: string
  description?: string
}

export interface ChooserRuntime {
  title: string
  /** Relative Markdown link of the runtime's page. */
  link: string
  summary: string
}

defineProps<{
  labels: ChooserLabels
  questions: ChooserQuestion[]
  runtimes: Record<RuntimePage, ChooserRuntime>
  notes: Record<RuntimeNoteId, string>
}>()

const answers = ref<RuntimeQuestionId[]>([])
const choice = computed(() => chooseRuntime(answers.value))

const href = useLinkResolver()

// Notes that warn about a cost or a condition get the caution mark; the others are advice.
const cautionNotes = new Set<RuntimeNoteId>(['unsafeDocker', 'kataPodCertificate', 'noKvmDocker', 'sysboxDocker'])

// NOTICE: `rc-chooser-option` stays as a hook: `theme/rc.css` gives every hover surface its
// resting and hover outline by class name.
function optionClasses(isSelected: boolean) {
  return [
    'rc-chooser-option',
    'relative',
    'flex',
    'items-start',
    'gap-[0.625rem]',
    'w-full',
    'py-[0.625rem]',
    'pl-3',
    'pr-8',
    'rounded-[0.75rem]',
    'text-left',
    'cursor-pointer',
    '[transition:background-color_0.2s_ease,var(--rc-outline-transition)]',
    'motion-reduce:transition-none',
    'focus-visible:outline-2',
    'focus-visible:outline-solid',
    'focus-visible:outline-[hsl(var(--rc-accent))]',
    'focus-visible:outline-offset-2',
    ...isSelected
      ? ['bg-[hsl(var(--rc-accent)/0.16)]']
      : ['bg-[hsl(var(--background)/0.8)]', 'hover:bg-[hsl(var(--rc-accent)/0.08)]'],
  ]
}

function checkClasses(isSelected: boolean) {
  return [
    'absolute',
    'top-3',
    'right-3',
    'text-[0.875rem]',
    'text-[hsl(var(--rc-accent-text))]',
    'transition-opacity',
    'duration-200',
    'ease-[ease]',
    'motion-reduce:transition-none',
    isSelected ? 'opacity-100' : 'opacity-0',
  ]
}

const linkHover = ['[transition:background-color_0.2s_ease,var(--rc-outline-transition)]', 'motion-reduce:transition-none']

const focusRing = [
  'focus-visible:outline-2',
  'focus-visible:outline-solid',
  'focus-visible:outline-[hsl(var(--rc-accent))]',
  'focus-visible:outline-offset-2',
]

const smallHeading = ['text-[0.75rem]', 'font-semibold', 'text-[hsl(var(--muted-foreground)/0.85)]']

// NOTICE: `!` because `.docs-article :not(pre) > code` in `theme/rc.css` outranks one class.
const code = ['[&_code]:text-[0.75rem]!']
</script>

<!-- Like the Deployment Guide wizard: one soft surface, controls raised to the page colour. -->
<template>
  <section
    :class="[
      'not-prose',
      'grid',
      'grid-cols-[minmax(0,1.15fr)_minmax(0,1fr)]',
      'gap-5',
      'mt-6',
      'mb-10',
      'p-5',
      'rounded-[1.125rem]',
      'bg-[hsl(var(--secondary)/0.85)]',
      'dark:bg-[hsl(var(--secondary)/0.55)]',
      'max-[760px]:grid-cols-[minmax(0,1fr)]',
      'max-[760px]:p-4',
      ...code,
    ]"
  >
    <fieldset :class="['m-0', 'p-0', 'border-0', 'min-w-0']">
      <legend :class="['p-0', 'text-[1rem]', 'font-semibold', 'text-[hsl(var(--foreground))]']">
        {{ labels.title }}
      </legend>
      <!-- NOTICE: `!` because `.docs-article :where(p, li)` in `theme/rc.css` loads after the utilities. -->
      <p :class="['mt-1', 'mb-3.5', 'text-[0.8125rem]', 'text-[hsl(var(--muted-foreground))]!']">
        {{ labels.hint }}
      </p>
      <CheckboxGroupRoot v-model="answers" :roving-focus="false" :class="['flex', 'flex-col', 'gap-2']">
        <CheckboxRoot
          v-for="question in questions"
          :key="question.id"
          :value="question.id"
          :class="optionClasses(answers.includes(question.id))"
        >
          <span
            :class="['inline-flex', 'flex-none', 'items-center', 'justify-center', 'w-5', 'h-5', 'text-[1.0625rem]', 'text-[hsl(var(--rc-accent-text))]']"
            aria-hidden="true"
          ><span :class="question.icon" /></span>
          <span :class="['flex', 'flex-col', 'gap-0.5', 'min-w-0']">
            <span :class="['text-[0.875rem]', 'font-semibold', 'leading-[1.35]', 'text-[hsl(var(--foreground))]']">{{ question.title }}</span>
            <span v-if="question.description" :class="['text-[0.8125rem]', 'leading-[1.45]', 'text-[hsl(var(--muted-foreground))]']">{{ question.description }}</span>
          </span>
          <span :class="['i-lucide-check', ...checkClasses(answers.includes(question.id))]" aria-hidden="true" />
        </CheckboxRoot>
      </CheckboxGroupRoot>
    </fieldset>

    <div :class="['flex', 'flex-col', 'gap-3', 'min-w-0']" aria-live="polite">
      <div :class="smallHeading">
        {{ labels.recommended }}
      </div>
      <div :class="['flex', 'flex-col', 'gap-2']">
        <a
          v-for="runtime in choice.recommended"
          :key="runtime"
          :href="href(runtimes[runtime].link)"
          :class="[
            'flex',
            'items-center',
            'gap-3',
            'p-[0.875rem]',
            'rounded-[0.875rem]',
            'bg-[hsl(var(--rc-accent)/0.12)]',
            'hover:bg-[hsl(var(--rc-accent)/0.18)]',
            'text-[hsl(var(--foreground))]',
            'no-underline',
            ...linkHover,
            ...focusRing,
          ]"
        >
          <RuntimeLogo :name="runtimeLogos[runtime]" :size="32" aria-hidden="true" />
          <span :class="['flex', 'flex-1', 'flex-col', 'gap-0.5', 'min-w-0']">
            <span :class="['text-[1rem]', 'font-semibold']">{{ runtimes[runtime].title }}</span>
            <span :class="['text-[0.8125rem]', 'leading-[1.45]', 'text-[hsl(var(--foreground)/0.8)]']">
              <component :is="segment.code ? 'code' : 'span'" v-for="(segment, index) in segments(runtimes[runtime].summary)" :key="index">{{ segment.part }}</component>
            </span>
          </span>
          <span :class="['i-lucide-arrow-right', 'flex-none', 'text-[hsl(var(--rc-accent-text))]']" aria-hidden="true" />
        </a>
      </div>

      <p
        v-for="note in choice.notes"
        :key="note"
        :class="['flex', 'gap-2', 'm-0', 'text-[0.8125rem]', 'leading-[1.5]', 'text-[hsl(var(--foreground)/0.85)]!']"
      >
        <MarkIcon v-if="cautionNotes.has(note)" mark="partial" />
        <span v-else :class="['i-lucide-info', 'flex-none', 'mt-[0.1875rem]', 'text-[hsl(var(--rc-accent-text))]']" aria-hidden="true" />
        <span><component :is="segment.code ? 'code' : 'span'" v-for="(segment, index) in segments(notes[note])" :key="index">{{ segment.part }}</component></span>
      </p>

      <div v-if="choice.alternatives.length" :class="['flex', 'flex-wrap', 'items-center', 'gap-[0.375rem]']">
        <span :class="['mr-0.5', ...smallHeading]">{{ labels.alternatives }}</span>
        <a
          v-for="runtime in choice.alternatives"
          :key="runtime"
          :href="href(runtimes[runtime].link)"
          :class="[
            'inline-flex',
            'items-center',
            'gap-[0.375rem]',
            'py-[0.1875rem]',
            'pl-[0.375rem]',
            'pr-[0.625rem]',
            'rounded-[999px]',
            'bg-[hsl(var(--background)/0.8)]',
            'hover:bg-[hsl(var(--rc-accent)/0.1)]',
            'text-[0.8125rem]',
            'font-semibold',
            'text-[hsl(var(--foreground))]',
            'no-underline',
            ...linkHover,
          ]"
        >
          <RuntimeLogo :name="runtimeLogos[runtime]" :size="16" aria-hidden="true" />
          {{ runtimes[runtime].title }}
        </a>
      </div>

      <button
        v-if="answers.length"
        type="button"
        :class="[
          'inline-flex',
          'self-start',
          'items-center',
          'gap-[0.375rem]',
          'px-3',
          'py-[0.375rem]',
          'border-0',
          'rounded-[999px]',
          'bg-transparent',
          'hover:bg-[hsl(var(--background)/0.8)]',
          'text-[0.8125rem]',
          'text-[hsl(var(--muted-foreground))]',
          'cursor-pointer',
          ...linkHover,
        ]"
        @click="answers = []"
      >
        <span class="i-lucide-rotate-ccw" aria-hidden="true" />
        {{ labels.reset }}
      </button>
    </div>
  </section>
</template>
