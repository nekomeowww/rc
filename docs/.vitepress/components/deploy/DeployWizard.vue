<script setup lang="ts">
import type { RuntimeLogoName } from '../logos/RuntimeLogo.vue'
import type { Combination } from './CombinationGrid.vue'
import type { NeedId, ReadingId, RoleId } from './plan'

import { useData, withBase } from 'vitepress'
import { computed, nextTick, ref, useId } from 'vue'

import RuntimeLogo from '../logos/RuntimeLogo.vue'
import MarkIcon from '../shared/MarkIcon.vue'
import { combinationSpecs, planDeployment } from './plan'

/** Every word the wizard shows. The page supplies them, so each locale has its own. */
export interface WizardLabels {
  /** Titles of the three steps: the role, the needs, and the plan. */
  steps: [string, string, string]
  progress: string
  roleHint: string
  needsHint: string
  next: string
  back: string
  reset: string
  /** Prefix of the live summary under steps 1 and 2, such as "So far". */
  summary: string
  runtime: string
  preset: string
  install: string
  values: string
  /** Shown above the values snippet. */
  valuesHint: string
  reading: string
}

export interface WizardChoice<Id extends string> {
  id: Id
  icon: string
  title: string
  description?: string
}

export interface ReadingItem {
  title: string
  /** Relative Markdown link, resolved against the current page. */
  link: string
  description?: string
}

const props = defineProps<{
  labels: WizardLabels
  roles: WizardChoice<RoleId>[]
  needs: WizardChoice<NeedId>[]
  /** The same combinations that the "Common combinations" grid shows. */
  combinations: Combination[]
  reading: Record<ReadingId, ReadingItem>
  /** Text for the notes a plan can carry. */
  notes: Record<'unsafeDocker' | 'kataPodCertificate', string>
}>()

const id = useId()
const step = ref<1 | 2 | 3>(1)
const role = ref<RoleId>()
const selected = ref<NeedId[]>([])
const panel = ref<HTMLElement>()

const plan = computed(() => planDeployment(role.value, selected.value))
const combination = computed(() => props.combinations.find(item => item.id === plan.value.combination))
const runtimes = computed(() => combinationSpecs[plan.value.combination].runtimes)

const runtimeLabels: Record<'runc' | 'gvisor' | 'kata', { logo: RuntimeLogoName, label: string }> = {
  runc: { logo: 'runc', label: 'runc' },
  gvisor: { logo: 'gvisor', label: 'gVisor' },
  kata: { logo: 'kata-containers', label: 'Kata CLH' },
}

function canVisit(target: 1 | 2 | 3) {
  return target === 1 || role.value !== undefined
}

async function go(target: 1 | 2 | 3) {
  if (!canVisit(target))
    return
  step.value = target
  // Move focus to the new step so keyboard and screen reader users follow the change.
  await nextTick()
  panel.value?.focus()
}

function reset() {
  role.value = undefined
  selected.value = []
  void go(1)
}

const { page } = useData()

const schemePattern = /^[a-z][a-z\d+.-]*:/i

/** Turns a relative Markdown link into the clean URL of the page, like `Card.vue` does. */
function resolveLink(link: string) {
  if (schemePattern.test(link) || link.startsWith('#'))
    return link
  if (link.startsWith('/'))
    return withBase(link)

  const [path = '', hash] = link.split('#', 2)
  const segments = page.value.relativePath.split('/').slice(0, -1)
  for (const segment of path.split('/')) {
    if (segment === '..')
      segments.pop()
    else if (segment !== '.' && segment !== '')
      segments.push(segment)
  }

  const url = `/${segments.join('/')}`.replace(/(?:README|index)\.md$/, '').replace(/\.md$/, '')
  return withBase(hash ? `${url}#${hash}` : url)
}

/** Splits text on backticks so that odd segments render as `<code>`. */
function segments(text: string) {
  return text.split('`').map((part, index) => ({ part, code: index % 2 === 1 }))
}
</script>

<template>
  <section class="rc-wizard not-prose">
    <nav :aria-label="labels.progress">
      <ol class="rc-wizard-progress">
        <li v-for="(title, index) in labels.steps" :key="title">
          <button
            type="button"
            class="rc-wizard-step"
            :class="{ 'is-current': step === index + 1, 'is-done': step > index + 1 }"
            :disabled="!canVisit((index + 1) as 1 | 2 | 3)"
            :aria-current="step === index + 1 ? 'step' : undefined"
            :aria-label="`${index + 1}. ${title}`"
            @click="go((index + 1) as 1 | 2 | 3)"
          >
            <span class="rc-wizard-step-number" aria-hidden="true">
              <span v-if="step > index + 1" class="i-lucide-check" />
              <template v-else>{{ index + 1 }}</template>
            </span>
            <span class="rc-wizard-step-title">{{ title }}</span>
          </button>
        </li>
      </ol>
    </nav>

    <Transition name="rc-wizard-fade" mode="out-in">
      <div :key="step" ref="panel" class="rc-wizard-panel" tabindex="-1">
        <!-- Step 1: one role. Native radios give arrow-key navigation. -->
        <fieldset v-if="step === 1" class="rc-wizard-fieldset">
          <legend class="rc-wizard-legend">
            {{ labels.steps[0] }}
          </legend>
          <p class="rc-wizard-hint">
            {{ labels.roleHint }}
          </p>
          <div class="rc-wizard-options">
            <label
              v-for="choice in roles"
              :key="choice.id"
              class="rc-wizard-option"
              :class="{ 'is-selected': role === choice.id }"
            >
              <input v-model="role" class="sr-only" type="radio" :name="`${id}-role`" :value="choice.id">
              <span class="rc-wizard-option-icon" aria-hidden="true"><span :class="choice.icon" /></span>
              <span class="rc-wizard-option-text">
                <span class="rc-wizard-option-title">{{ choice.title }}</span>
                <span v-if="choice.description" class="rc-wizard-option-description">{{ choice.description }}</span>
              </span>
            </label>
          </div>
        </fieldset>

        <!-- Step 2: any number of needs. -->
        <fieldset v-else-if="step === 2" class="rc-wizard-fieldset">
          <legend class="rc-wizard-legend">
            {{ labels.steps[1] }}
          </legend>
          <p class="rc-wizard-hint">
            {{ labels.needsHint }}
          </p>
          <div class="rc-wizard-options is-chips">
            <label
              v-for="choice in needs"
              :key="choice.id"
              class="rc-wizard-option"
              :class="{ 'is-selected': selected.includes(choice.id) }"
            >
              <input v-model="selected" class="sr-only" type="checkbox" :value="choice.id">
              <span class="rc-wizard-option-icon" aria-hidden="true"><span :class="choice.icon" /></span>
              <span class="rc-wizard-option-text">
                <span class="rc-wizard-option-title">{{ choice.title }}</span>
                <span v-if="choice.description" class="rc-wizard-option-description">{{ choice.description }}</span>
              </span>
              <span class="rc-wizard-check i-lucide-check" aria-hidden="true" />
            </label>
          </div>
        </fieldset>

        <!-- Step 3: the plan. -->
        <div v-else class="rc-wizard-result" aria-live="polite">
          <div v-if="combination" class="rc-wizard-goal">
            <span class="rc-wizard-option-icon" aria-hidden="true"><span :class="combination.icon" /></span>
            <strong>{{ combination.goal }}</strong>
          </div>

          <dl class="rc-wizard-facts">
            <div>
              <dt>{{ labels.runtime }}</dt>
              <dd>
                <span v-for="runtime in runtimes" :key="runtime" class="rc-wizard-runtime">
                  <RuntimeLogo :name="runtimeLabels[runtime].logo" :size="16" aria-hidden="true" />
                  {{ runtimeLabels[runtime].label }}
                </span>
              </dd>
            </div>
            <div v-for="setting in combination?.settings ?? []" :key="setting.label">
              <dt>{{ setting.label }}</dt>
              <dd>
                <span v-for="value in (Array.isArray(setting.value) ? setting.value : [setting.value])" :key="value" class="rc-wizard-chip">
                  <component :is="segment.code ? 'code' : 'span'" v-for="(segment, index) in segments(value)" :key="index">{{ segment.part }}</component>
                </span>
              </dd>
            </div>
            <div>
              <dt>{{ labels.preset }}</dt>
              <dd><span class="rc-wizard-chip"><code>charts/rc/examples/{{ plan.preset }}</code></span></dd>
            </div>
          </dl>

          <!-- Both plan notes warn about a condition, so they carry the caution mark. -->
          <p v-for="note in plan.notes" :key="note" class="rc-wizard-note">
            <MarkIcon mark="partial" />
            <span><component :is="segment.code ? 'code' : 'span'" v-for="(segment, index) in segments(notes[note])" :key="index">{{ segment.part }}</component></span>
          </p>

          <div class="rc-wizard-block">
            <div class="rc-wizard-block-title">
              {{ labels.install }}
            </div>
            <pre class="rc-wizard-code"><code>helm upgrade --install rc oci://ghcr.io/nekomeowww/rc/charts/rc \
  --namespace rc-system --create-namespace \
  -f charts/rc/examples/{{ plan.preset }} \
  -f my-overrides.yaml</code></pre>
          </div>

          <div v-if="plan.values" class="rc-wizard-block">
            <div class="rc-wizard-block-title">
              {{ labels.values }}
            </div>
            <p class="rc-wizard-hint">
              {{ labels.valuesHint }}
            </p>
            <pre class="rc-wizard-code"><code>{{ plan.values }}</code></pre>
          </div>

          <div class="rc-wizard-block">
            <div class="rc-wizard-block-title">
              {{ labels.reading }}
            </div>
            <ol class="rc-wizard-reading">
              <li v-for="item in plan.reading" :key="item">
                <a :href="resolveLink(reading[item].link)">{{ reading[item].title }}</a>
                <span v-if="reading[item].description" class="rc-wizard-reading-description">{{ reading[item].description }}</span>
              </li>
            </ol>
          </div>
        </div>
      </div>
    </Transition>

    <footer class="rc-wizard-footer">
      <p v-if="step < 3" class="rc-wizard-summary">
        <span class="rc-wizard-summary-label">{{ labels.summary }}</span>
        <span v-for="runtime in runtimes" :key="runtime" class="rc-wizard-runtime is-small">
          <RuntimeLogo :name="runtimeLabels[runtime].logo" :size="14" aria-hidden="true" />
          {{ runtimeLabels[runtime].label }}
        </span>
        <code>{{ plan.preset }}</code>
      </p>
      <div class="rc-wizard-actions">
        <button v-if="step > 1" type="button" class="rc-wizard-button" @click="go((step - 1) as 1 | 2)">
          <span class="i-lucide-arrow-left" aria-hidden="true" />
          {{ labels.back }}
        </button>
        <button v-if="role || selected.length" type="button" class="rc-wizard-button is-quiet" @click="reset">
          <span class="i-lucide-rotate-ccw" aria-hidden="true" />
          {{ labels.reset }}
        </button>
        <button
          v-if="step < 3"
          type="button"
          class="rc-wizard-button is-primary"
          :disabled="!role"
          @click="go((step + 1) as 2 | 3)"
        >
          {{ labels.next }}
          <span class="i-lucide-arrow-right" aria-hidden="true" />
        </button>
      </div>
    </footer>
  </section>
</template>

<style scoped>
.rc-wizard {
  margin: 1.5rem 0 2.5rem;
  padding: 1.25rem;
  border-radius: 1.125rem;
  /*
   * No borders anywhere: the wizard is one soft surface like `Card.vue`, the controls on it
   * are raised to the page colour, and hover and selection show as an accent tint.
   */
  background: hsl(var(--secondary) / 0.85);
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

/* Progress */
.rc-wizard-progress {
  display: flex;
  gap: 0.5rem;
  margin: 0 0 1.25rem;
  padding: 0;
  list-style: none;
}

/* `margin: 0` cancels the article's `li + li` spacing, which pushed steps 2 and 3 down. */
.rc-wizard-progress li {
  flex: 1;
  min-width: 0;
  margin: 0;
}

.rc-wizard-step {
  display: flex;
  align-items: center;
  gap: 0.5rem;
  width: 100%;
  padding: 0.5rem 0.625rem;
  border: 0;
  border-radius: 999px;
  background: hsl(var(--background) / 0.8);
  color: hsl(var(--muted-foreground));
  font-size: 0.8125rem;
  text-align: left;
  cursor: pointer;
  transition: color 0.2s ease, background-color 0.2s ease;
}

.rc-wizard-step:disabled {
  cursor: not-allowed;
  opacity: 0.55;
}

.rc-wizard-step.is-current {
  background: hsl(var(--rc-accent) / 0.14);
  color: hsl(var(--foreground));
}

.rc-wizard-step.is-done {
  color: hsl(var(--foreground) / 0.85);
}

.rc-wizard-step-number {
  display: inline-flex;
  flex: none;
  align-items: center;
  justify-content: center;
  width: 1.375rem;
  height: 1.375rem;
  border-radius: 999px;
  background: hsl(var(--muted));
  font-size: 0.75rem;
  font-weight: 600;
}

.rc-wizard-step.is-current .rc-wizard-step-number,
.rc-wizard-step.is-done .rc-wizard-step-number {
  background: hsl(var(--rc-accent));
  color: hsl(var(--rc-accent-foreground));
}

.rc-wizard-step-title {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* Panels */
.rc-wizard-panel {
  outline: none;
}

.rc-wizard-fieldset {
  margin: 0;
  padding: 0;
  border: 0;
}

.rc-wizard-legend {
  padding: 0;
  font-size: 1rem;
  font-weight: 600;
  color: hsl(var(--foreground));
}

.rc-wizard-hint {
  margin: 0.25rem 0 0.875rem;
  font-size: 0.8125rem;
  color: hsl(var(--muted-foreground));
}

.rc-wizard-options {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(min(100%, 15rem), 1fr));
  gap: 0.625rem;
}

.rc-wizard-options.is-chips {
  grid-template-columns: repeat(auto-fill, minmax(min(100%, 13rem), 1fr));
}

.rc-wizard-option {
  position: relative;
  display: flex;
  align-items: flex-start;
  gap: 0.625rem;
  padding: 0.75rem;
  border-radius: 0.75rem;
  background: hsl(var(--background) / 0.8);
  cursor: pointer;
  transition: background-color 0.2s ease, var(--rc-outline-transition);
}

.rc-wizard-option:hover {
  background: hsl(var(--rc-accent) / 0.08);
}

.rc-wizard-option.is-selected {
  background: hsl(var(--rc-accent) / 0.16);
}

.rc-wizard-option:has(input:focus-visible) {
  outline: 2px solid hsl(var(--rc-accent));
  outline-offset: 2px;
}

.rc-wizard-option-icon {
  display: inline-flex;
  flex: none;
  align-items: center;
  justify-content: center;
  width: 1.25rem;
  height: 1.25rem;
  font-size: 1.125rem;
  color: hsl(var(--rc-accent-text));
}

.rc-wizard-option-text {
  display: flex;
  flex-direction: column;
  gap: 0.125rem;
  min-width: 0;
}

.rc-wizard-option-title {
  font-size: 0.875rem;
  font-weight: 600;
  line-height: 1.35;
  color: hsl(var(--foreground));
}

.rc-wizard-option-description {
  font-size: 0.8125rem;
  line-height: 1.45;
  color: hsl(var(--muted-foreground));
}

.rc-wizard-check {
  position: absolute;
  top: 0.625rem;
  right: 0.625rem;
  font-size: 0.875rem;
  color: hsl(var(--rc-accent-text));
  opacity: 0;
  transition: opacity 0.2s ease;
}

.rc-wizard-option.is-selected .rc-wizard-check {
  opacity: 1;
}

/* Result */
.rc-wizard-goal {
  display: flex;
  align-items: center;
  gap: 0.625rem;
  margin-bottom: 0.875rem;
  font-size: 1rem;
  color: hsl(var(--foreground));
}

.rc-wizard-facts {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(min(100%, 13rem), 1fr));
  gap: 0.75rem 1rem;
  margin: 0;
}

.rc-wizard-facts dt {
  margin-bottom: 0.25rem;
  font-size: 0.75rem;
  font-weight: 600;
  color: hsl(var(--muted-foreground) / 0.85);
}

.rc-wizard-facts dd {
  display: flex;
  flex-wrap: wrap;
  gap: 0.375rem;
  margin: 0;
}

.rc-wizard-runtime {
  display: inline-flex;
  align-items: center;
  gap: 0.375rem;
  padding: 0.25rem 0.625rem 0.25rem 0.4375rem;
  border-radius: 999px;
  background: hsl(var(--background) / 0.8);
  color: hsl(var(--foreground));
  font-size: 0.8125rem;
  font-weight: 600;
}

.rc-wizard-runtime.is-small {
  padding: 0.0625rem 0.5rem;
  font-size: 0.75rem;
}

.rc-wizard-chip {
  display: inline-block;
  padding: 0.125rem 0.5rem;
  border-radius: 0.375rem;
  background: hsl(var(--background) / 0.8);
  font-size: 0.8125rem;
  line-height: 1.5;
  color: hsl(var(--foreground) / 0.85);
}

.rc-wizard-chip code,
.rc-wizard-summary code,
.rc-wizard-note code {
  font-size: 0.75rem;
}

/* The chip is the surface; the inline-code frame of the theme would double it. */
.rc-wizard-chip code {
  padding: 0;
  border: 0;
  background: none;
}

.rc-wizard-note {
  display: flex;
  gap: 0.5rem;
  margin: 0.875rem 0 0;
  padding: 0.625rem 0.75rem;
  border-radius: 0.625rem;
  background: hsl(var(--rc-accent) / 0.08);
  font-size: 0.8125rem;
  line-height: 1.5;
  color: hsl(var(--foreground) / 0.9);
}

.rc-wizard-note > span:first-child {
  flex: none;
  margin-top: 0.1875rem;
}

.rc-wizard-block {
  margin-top: 1.125rem;
}

.rc-wizard-block-title {
  font-size: 0.875rem;
  font-weight: 600;
  color: hsl(var(--foreground));
}

.rc-wizard-block-title + .rc-wizard-code {
  margin-top: 0.5rem;
}

.rc-wizard-code {
  margin: 0;
  padding: 0.75rem 0.875rem;
  overflow-x: auto;
  border-radius: 0.625rem;
  background: hsl(var(--background) / 0.8);
  font-size: 0.8125rem;
  line-height: 1.55;
}

.rc-wizard-reading {
  margin: 0.5rem 0 0;
  padding-left: 1.375rem;
  font-size: 0.875rem;
  line-height: 1.6;
}

.rc-wizard-reading li + li {
  margin-top: 0.25rem;
}

.rc-wizard-reading a {
  font-weight: 500;
  color: hsl(var(--rc-accent-text));
  text-decoration: underline;
  text-decoration-color: hsl(var(--rc-accent) / 0.35);
  text-underline-offset: 0.2em;
}

.rc-wizard-reading-description {
  color: hsl(var(--muted-foreground));
}

.rc-wizard-reading-description::before {
  content: ' — ';
}

/* Footer */
.rc-wizard-footer {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 0.75rem;
  margin-top: 1.25rem;
  padding-top: 1rem;
  border-top: 1px solid hsl(var(--border));
}

.rc-wizard-summary {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.375rem;
  margin: 0;
  font-size: 0.8125rem;
  color: hsl(var(--muted-foreground));
}

.rc-wizard-actions {
  display: flex;
  gap: 0.5rem;
  margin-left: auto;
}

.rc-wizard-button {
  display: inline-flex;
  align-items: center;
  gap: 0.375rem;
  padding: 0.4375rem 0.875rem;
  border: 0;
  border-radius: 999px;
  background: hsl(var(--background) / 0.8);
  color: hsl(var(--foreground));
  font-size: 0.8125rem;
  font-weight: 500;
  cursor: pointer;
  transition: background-color 0.2s ease, var(--rc-outline-transition);
}

.rc-wizard-button:hover:not(:disabled) {
  background: hsl(var(--rc-accent) / 0.12);
}

.rc-wizard-button:focus-visible {
  outline: 2px solid hsl(var(--rc-accent));
  outline-offset: 2px;
}

.rc-wizard-button.is-quiet {
  background: transparent;
  color: hsl(var(--muted-foreground));
}

.rc-wizard-button.is-primary,
.rc-wizard-button.is-primary:hover:not(:disabled) {
  background: hsl(var(--rc-accent));
  color: hsl(var(--rc-accent-foreground));
}

.rc-wizard-button:disabled {
  cursor: not-allowed;
  opacity: 0.5;
}

/* Step change */
.rc-wizard-fade-enter-active,
.rc-wizard-fade-leave-active {
  transition: opacity 0.18s ease, transform 0.18s ease;
}

.rc-wizard-fade-enter-from {
  opacity: 0;
  transform: translateY(4px);
}

.rc-wizard-fade-leave-to {
  opacity: 0;
}

@media (max-width: 640px) {
  .rc-wizard-step-title {
    display: none;
  }

  .rc-wizard-step {
    justify-content: center;
  }
}

@media (prefers-reduced-motion: reduce) {
  .rc-wizard-step,
  .rc-wizard-option,
  .rc-wizard-check,
  .rc-wizard-button,
  .rc-wizard-fade-enter-active,
  .rc-wizard-fade-leave-active {
    transition: none;
  }

  .rc-wizard-fade-enter-from {
    transform: none;
  }
}
</style>

<style>
/* Unscoped: dark mode is a class on `<html>`. */
.dark .rc-wizard {
  background: hsl(var(--secondary) / 0.55);
}
</style>
