<script setup lang="ts">
import type { RuntimeNoteId, RuntimePage, RuntimeQuestionId } from '../deploy/plan'
import type { RuntimeLogoName } from '../logos/RuntimeLogo.vue'

import { useData } from 'vitepress'
import { computed, ref } from 'vue'

import { chooseRuntime } from '../deploy/plan'
import RuntimeLogo from '../logos/RuntimeLogo.vue'
import MarkIcon from '../shared/MarkIcon.vue'
import { resolveLink } from '../shared/resolveLink'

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

const logos: Record<RuntimePage, RuntimeLogoName> = {
  runc: 'runc',
  gvisor: 'gvisor',
  kata: 'kata-containers',
  sysbox: 'sysbox',
}

const answers = ref<RuntimeQuestionId[]>([])
const choice = computed(() => chooseRuntime(answers.value))

const { page } = useData()

function href(link: string) {
  return resolveLink(link, page.value.relativePath)
}

// Notes that warn about a cost or a condition get the caution mark; the others are advice.
const cautionNotes = new Set<RuntimeNoteId>(['unsafeDocker', 'kataPodCertificate', 'noKvmDocker', 'sysboxDocker'])

/** Splits text on backticks so that odd segments render as `<code>`. */
function segments(text: string) {
  return text.split('`').map((part, index) => ({ part, code: index % 2 === 1 }))
}
</script>

<template>
  <section class="rc-chooser not-prose">
    <fieldset class="rc-chooser-fieldset">
      <legend class="rc-chooser-legend">
        {{ labels.title }}
      </legend>
      <p class="rc-chooser-hint">
        {{ labels.hint }}
      </p>
      <div class="rc-chooser-options">
        <label
          v-for="question in questions"
          :key="question.id"
          class="rc-chooser-option"
          :class="{ 'is-selected': answers.includes(question.id) }"
        >
          <input v-model="answers" class="sr-only" type="checkbox" :value="question.id">
          <span class="rc-chooser-option-icon" aria-hidden="true"><span :class="question.icon" /></span>
          <span class="rc-chooser-option-text">
            <span class="rc-chooser-option-title">{{ question.title }}</span>
            <span v-if="question.description" class="rc-chooser-option-description">{{ question.description }}</span>
          </span>
          <span class="rc-chooser-check i-lucide-check" aria-hidden="true" />
        </label>
      </div>
    </fieldset>

    <div class="rc-chooser-result" aria-live="polite">
      <div class="rc-chooser-result-title">
        {{ labels.recommended }}
      </div>
      <div class="rc-chooser-picks">
        <a
          v-for="runtime in choice.recommended"
          :key="runtime"
          :href="href(runtimes[runtime].link)"
          class="rc-chooser-pick"
        >
          <RuntimeLogo :name="logos[runtime]" :size="32" aria-hidden="true" />
          <span class="rc-chooser-pick-text">
            <span class="rc-chooser-pick-title">{{ runtimes[runtime].title }}</span>
            <span class="rc-chooser-pick-summary">
              <component :is="segment.code ? 'code' : 'span'" v-for="(segment, index) in segments(runtimes[runtime].summary)" :key="index">{{ segment.part }}</component>
            </span>
          </span>
          <span class="rc-chooser-pick-arrow i-lucide-arrow-right" aria-hidden="true" />
        </a>
      </div>

      <p v-for="note in choice.notes" :key="note" class="rc-chooser-note">
        <MarkIcon v-if="cautionNotes.has(note)" mark="partial" />
        <span v-else class="i-lucide-info" aria-hidden="true" />
        <span><component :is="segment.code ? 'code' : 'span'" v-for="(segment, index) in segments(notes[note])" :key="index">{{ segment.part }}</component></span>
      </p>

      <div v-if="choice.alternatives.length" class="rc-chooser-alternatives">
        <span class="rc-chooser-alternatives-label">{{ labels.alternatives }}</span>
        <a v-for="runtime in choice.alternatives" :key="runtime" :href="href(runtimes[runtime].link)" class="rc-chooser-alternative">
          <RuntimeLogo :name="logos[runtime]" :size="16" aria-hidden="true" />
          {{ runtimes[runtime].title }}
        </a>
      </div>

      <button v-if="answers.length" type="button" class="rc-chooser-reset" @click="answers = []">
        <span class="i-lucide-rotate-ccw" aria-hidden="true" />
        {{ labels.reset }}
      </button>
    </div>
  </section>
</template>

<style scoped>
/* Like the Deployment Guide wizard: one soft surface, controls raised to the page colour. */
.rc-chooser {
  display: grid;
  grid-template-columns: minmax(0, 1.15fr) minmax(0, 1fr);
  gap: 1.25rem;
  margin: 1.5rem 0 2.5rem;
  padding: 1.25rem;
  border-radius: 1.125rem;
  background: hsl(var(--secondary) / 0.85);
}

@media (max-width: 760px) {
  .rc-chooser {
    grid-template-columns: minmax(0, 1fr);
    padding: 1rem;
  }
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

.rc-chooser-fieldset {
  margin: 0;
  padding: 0;
  border: 0;
  min-width: 0;
}

.rc-chooser-legend {
  padding: 0;
  font-size: 1rem;
  font-weight: 600;
  color: hsl(var(--foreground));
}

.rc-chooser-hint {
  margin: 0.25rem 0 0.875rem;
  font-size: 0.8125rem;
  color: hsl(var(--muted-foreground));
}

.rc-chooser-options {
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
}

.rc-chooser-option {
  position: relative;
  display: flex;
  align-items: flex-start;
  gap: 0.625rem;
  padding: 0.625rem 2rem 0.625rem 0.75rem;
  border-radius: 0.75rem;
  background: hsl(var(--background) / 0.8);
  cursor: pointer;
  transition: background-color 0.2s ease, var(--rc-outline-transition);
}

.rc-chooser-option:hover {
  background: hsl(var(--rc-accent) / 0.08);
}

.rc-chooser-option.is-selected {
  background: hsl(var(--rc-accent) / 0.16);
}

.rc-chooser-option:has(input:focus-visible) {
  outline: 2px solid hsl(var(--rc-accent));
  outline-offset: 2px;
}

.rc-chooser-option-icon {
  display: inline-flex;
  flex: none;
  align-items: center;
  justify-content: center;
  width: 1.25rem;
  height: 1.25rem;
  font-size: 1.0625rem;
  color: hsl(var(--rc-accent-text));
}

.rc-chooser-option-text {
  display: flex;
  flex-direction: column;
  gap: 0.125rem;
  min-width: 0;
}

.rc-chooser-option-title {
  font-size: 0.875rem;
  font-weight: 600;
  line-height: 1.35;
  color: hsl(var(--foreground));
}

.rc-chooser-option-description {
  font-size: 0.8125rem;
  line-height: 1.45;
  color: hsl(var(--muted-foreground));
}

.rc-chooser-check {
  position: absolute;
  top: 0.75rem;
  right: 0.75rem;
  font-size: 0.875rem;
  color: hsl(var(--rc-accent-text));
  opacity: 0;
  transition: opacity 0.2s ease;
}

.rc-chooser-option.is-selected .rc-chooser-check {
  opacity: 1;
}

.rc-chooser-result {
  display: flex;
  flex-direction: column;
  gap: 0.75rem;
  min-width: 0;
}

.rc-chooser-result-title {
  font-size: 0.75rem;
  font-weight: 600;
  color: hsl(var(--muted-foreground) / 0.85);
}

.rc-chooser-picks {
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
}

.rc-chooser-pick {
  display: flex;
  align-items: center;
  gap: 0.75rem;
  padding: 0.875rem;
  border-radius: 0.875rem;
  background: hsl(var(--rc-accent) / 0.12);
  color: hsl(var(--foreground));
  text-decoration: none;
  transition: background-color 0.2s ease, var(--rc-outline-transition);
}

.rc-chooser-pick:hover {
  background: hsl(var(--rc-accent) / 0.18);
}

.rc-chooser-pick:focus-visible {
  outline: 2px solid hsl(var(--rc-accent));
  outline-offset: 2px;
}

.rc-chooser-pick-text {
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 0.125rem;
  min-width: 0;
}

.rc-chooser-pick-title {
  font-size: 1rem;
  font-weight: 600;
}

.rc-chooser-pick-summary {
  font-size: 0.8125rem;
  line-height: 1.45;
  color: hsl(var(--foreground) / 0.8);
}

.rc-chooser-pick-arrow {
  flex: none;
  color: hsl(var(--rc-accent-text));
}

.rc-chooser-note {
  display: flex;
  gap: 0.5rem;
  margin: 0;
  font-size: 0.8125rem;
  line-height: 1.5;
  color: hsl(var(--foreground) / 0.85);
}

.rc-chooser-note > span:first-child {
  flex: none;
  margin-top: 0.1875rem;
}

.rc-chooser-note > .i-lucide-info {
  color: hsl(var(--rc-accent-text));
}

.rc-chooser code {
  font-size: 0.75rem;
}

.rc-chooser-alternatives {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.375rem;
}

.rc-chooser-alternatives-label {
  margin-right: 0.125rem;
  font-size: 0.75rem;
  font-weight: 600;
  color: hsl(var(--muted-foreground) / 0.85);
}

.rc-chooser-alternative {
  display: inline-flex;
  align-items: center;
  gap: 0.375rem;
  padding: 0.1875rem 0.625rem 0.1875rem 0.375rem;
  border-radius: 999px;
  background: hsl(var(--background) / 0.8);
  font-size: 0.8125rem;
  font-weight: 600;
  color: hsl(var(--foreground));
  text-decoration: none;
  transition: background-color 0.2s ease, var(--rc-outline-transition);
}

.rc-chooser-alternative:hover {
  background: hsl(var(--rc-accent) / 0.1);
}

.rc-chooser-reset {
  display: inline-flex;
  align-self: flex-start;
  align-items: center;
  gap: 0.375rem;
  padding: 0.375rem 0.75rem;
  border: 0;
  border-radius: 999px;
  background: transparent;
  font-size: 0.8125rem;
  color: hsl(var(--muted-foreground));
  cursor: pointer;
  transition: background-color 0.2s ease, var(--rc-outline-transition);
}

.rc-chooser-reset:hover {
  background: hsl(var(--background) / 0.8);
}

@media (prefers-reduced-motion: reduce) {
  .rc-chooser-option,
  .rc-chooser-check,
  .rc-chooser-pick,
  .rc-chooser-alternative,
  .rc-chooser-reset {
    transition: none;
  }
}
</style>

<style>
/* Unscoped: dark mode is a class on `<html>`. */
.dark .rc-chooser {
  background: hsl(var(--secondary) / 0.55);
}
</style>
