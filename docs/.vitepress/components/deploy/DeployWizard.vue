<script setup lang="ts">
import type { Combination } from './CombinationGrid.vue'
import type { NeedId, ReadingId, RoleId } from './plan'

import { CheckboxGroupRoot, CheckboxRoot, RadioGroupItem, RadioGroupRoot } from 'reka-ui'
import { computed, nextTick, ref } from 'vue'

import { useLinkResolver } from '../../composables/use-page-link'
import RuntimeLogo from '../logos/RuntimeLogo.vue'
import { segments } from '../shared/marks'
import MarkIcon from '../shared/MarkIcon.vue'
import { combinationSpecs, planDeployment, runtimeChips } from './plan'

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

type Step = 1 | 2 | 3

const step = ref<Step>(1)
const role = ref<RoleId>()
const selected = ref<NeedId[]>([])
const panel = ref<HTMLElement>()

const plan = computed(() => planDeployment(role.value, selected.value))
const combination = computed(() => props.combinations.find(item => item.id === plan.value.combination))
const runtimes = computed(() => combinationSpecs[plan.value.combination].runtimes)

function canVisit(target: Step) {
  return target === 1 || role.value !== undefined
}

async function go(target: Step) {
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

const resolveLink = useLinkResolver()

function stepClasses(index: number) {
  const current = step.value === index
  const done = step.value > index
  return [
    'flex',
    'items-center',
    'gap-2',
    'w-full',
    'px-[0.625rem]',
    'py-2',
    'border-0',
    'rounded-[999px]',
    'text-[0.8125rem]',
    'text-left',
    'cursor-pointer',
    'transition-[color,background-color]',
    'duration-200',
    'ease-[ease]',
    'motion-reduce:transition-none',
    'disabled:cursor-not-allowed',
    'disabled:opacity-55',
    'max-[640px]:justify-center',
    current ? 'bg-[hsl(var(--rc-accent)/0.14)]' : 'bg-[hsl(var(--background)/0.8)]',
    current
      ? 'text-[hsl(var(--foreground))]'
      : done ? 'text-[hsl(var(--foreground)/0.85)]' : 'text-[hsl(var(--muted-foreground))]',
  ]
}

function stepNumberClasses(index: number) {
  return [
    'inline-flex',
    'flex-none',
    'items-center',
    'justify-center',
    'w-[1.375rem]',
    'h-[1.375rem]',
    'rounded-[999px]',
    'text-[0.75rem]',
    'font-semibold',
    ...step.value >= index
      ? ['bg-[hsl(var(--rc-accent))]', 'text-[hsl(var(--rc-accent-foreground))]']
      : ['bg-[hsl(var(--muted))]'],
  ]
}

// NOTICE: `rc-wizard-option` stays as a hook: `theme/rc.css` gives every hover surface its
// resting and hover outline by class name.
function optionClasses(isSelected: boolean) {
  return [
    'rc-wizard-option',
    'relative',
    'flex',
    'items-start',
    'gap-[0.625rem]',
    'w-full',
    'p-3',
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

const optionIcon = [
  'inline-flex',
  'flex-none',
  'items-center',
  'justify-center',
  'w-5',
  'h-5',
  'text-[1.125rem]',
  'text-[hsl(var(--rc-accent-text))]',
]

function checkClasses(isSelected: boolean) {
  return [
    'absolute',
    'top-[0.625rem]',
    'right-[0.625rem]',
    'text-[0.875rem]',
    'text-[hsl(var(--rc-accent-text))]',
    'transition-opacity',
    'duration-200',
    'ease-[ease]',
    'motion-reduce:transition-none',
    isSelected ? 'opacity-100' : 'opacity-0',
  ]
}

function runtimeClasses(small: boolean) {
  return [
    'inline-flex',
    'items-center',
    'gap-[0.375rem]',
    'rounded-[999px]',
    'bg-[hsl(var(--background)/0.8)]',
    'text-[hsl(var(--foreground))]',
    'font-semibold',
    ...small
      ? ['px-2', 'py-[0.0625rem]', 'text-[0.75rem]']
      : ['pl-[0.4375rem]', 'pr-[0.625rem]', 'py-1', 'text-[0.8125rem]'],
  ]
}

type ButtonVariant = 'default' | 'quiet' | 'primary'

const buttonVariants: Record<ButtonVariant, string[]> = {
  default: ['bg-[hsl(var(--background)/0.8)]', 'text-[hsl(var(--foreground))]', 'hover:enabled:bg-[hsl(var(--rc-accent)/0.12)]'],
  quiet: ['bg-transparent', 'text-[hsl(var(--muted-foreground))]', 'hover:enabled:bg-[hsl(var(--rc-accent)/0.12)]'],
  primary: ['bg-[hsl(var(--rc-accent))]', 'text-[hsl(var(--rc-accent-foreground))]'],
}

function buttonClasses(variant: ButtonVariant) {
  return [
    'inline-flex',
    'items-center',
    'gap-[0.375rem]',
    'px-[0.875rem]',
    'py-[0.4375rem]',
    'border-0',
    'rounded-[999px]',
    'text-[0.8125rem]',
    'font-medium',
    'cursor-pointer',
    '[transition:background-color_0.2s_ease,var(--rc-outline-transition)]',
    'motion-reduce:transition-none',
    'focus-visible:outline-2',
    'focus-visible:outline-solid',
    'focus-visible:outline-[hsl(var(--rc-accent))]',
    'focus-visible:outline-offset-2',
    'disabled:cursor-not-allowed',
    'disabled:opacity-50',
    ...buttonVariants[variant],
  ]
}

const legend = ['p-0', 'text-[1rem]', 'font-semibold', 'text-[hsl(var(--foreground))]']

// NOTICE: `!` on paragraph colours and list margins because `.docs-article :where(p, li)`,
// `:where(ul, ol)`, and `:where(li + li)` in `theme/rc.css` load after the utilities and
// match with the same specificity. The same holds for inline code below.
const hint = ['mt-1', 'mb-3.5', 'text-[0.8125rem]', 'text-[hsl(var(--muted-foreground))]!']

const chip = [
  'inline-block',
  'px-2',
  'py-0.5',
  'rounded-[0.375rem]',
  'bg-[hsl(var(--background)/0.8)]',
  'text-[0.8125rem]',
  'leading-[1.5]',
  'text-[hsl(var(--foreground)/0.85)]',
]

// The chip is the surface; the inline-code frame of the theme would double it.
const chipCode = ['p-0!', 'border-0!', 'bg-transparent!', 'text-[0.75rem]!']

const blockTitle = ['text-[0.875rem]', 'font-semibold', 'text-[hsl(var(--foreground))]']

const codeBlock = [
  'm-0',
  'px-[0.875rem]',
  'py-3',
  'overflow-x-auto',
  'rounded-[0.625rem]',
  'bg-[hsl(var(--background)/0.8)]',
  'text-[0.8125rem]',
  'leading-[1.55]',
]

const readingDescription = ['text-[hsl(var(--muted-foreground))]', 'before:content-["_—_"]']

const facts = {
  dt: ['mb-1', 'text-[0.75rem]', 'font-semibold', 'text-[hsl(var(--muted-foreground)/0.85)]'],
  dd: ['flex', 'flex-wrap', 'gap-[0.375rem]', 'm-0'],
}
</script>

<!--
  No borders anywhere: the wizard is one soft surface like `Card.vue`, the controls on it
  are raised to the page colour, and hover and selection show as an accent tint.
-->
<template>
  <section :class="['not-prose', 'mt-6', 'mb-10', 'p-5', 'rounded-[1.125rem]', 'bg-[hsl(var(--secondary)/0.85)]', 'dark:bg-[hsl(var(--secondary)/0.55)]']">
    <nav :aria-label="labels.progress">
      <ol :class="['flex', 'gap-2', 'mt-0!', 'mb-5!', 'p-0', 'list-none']">
        <li v-for="(title, index) in labels.steps" :key="title" :class="['flex-1', 'min-w-0', 'm-0!']">
          <button
            type="button"
            :class="stepClasses(index + 1)"
            :disabled="!canVisit((index + 1) as Step)"
            :aria-current="step === index + 1 ? 'step' : undefined"
            :aria-label="`${index + 1}. ${title}`"
            @click="go((index + 1) as Step)"
          >
            <span :class="stepNumberClasses(index + 1)" aria-hidden="true">
              <span v-if="step > index + 1" class="i-lucide-check" />
              <template v-else>{{ index + 1 }}</template>
            </span>
            <span :class="['overflow-hidden', 'text-ellipsis', 'whitespace-nowrap', 'max-[640px]:hidden']">{{ title }}</span>
          </button>
        </li>
      </ol>
    </nav>

    <Transition
      mode="out-in"
      enter-active-class="transition-[opacity,transform] duration-180 ease-[ease] motion-reduce:transition-none"
      leave-active-class="transition-[opacity,transform] duration-180 ease-[ease] motion-reduce:transition-none"
      enter-from-class="opacity-0 [transform:translateY(4px)] motion-reduce:[transform:none]"
      leave-to-class="opacity-0"
    >
      <div :key="step" ref="panel" :class="['[outline:none]']" tabindex="-1">
        <!-- Step 1: one role. The radio group gives arrow-key navigation. -->
        <fieldset v-if="step === 1" :class="['m-0', 'p-0', 'border-0']">
          <legend :class="legend">
            {{ labels.steps[0] }}
          </legend>
          <p :class="hint">
            {{ labels.roleHint }}
          </p>
          <RadioGroupRoot
            v-model="role"
            :class="['grid', 'grid-cols-[repeat(auto-fill,minmax(min(100%,15rem),1fr))]', 'gap-[0.625rem]']"
          >
            <RadioGroupItem
              v-for="choice in roles"
              :key="choice.id"
              :value="choice.id"
              :class="optionClasses(role === choice.id)"
            >
              <span :class="optionIcon" aria-hidden="true"><span :class="choice.icon" /></span>
              <span :class="['flex', 'flex-col', 'gap-0.5', 'min-w-0']">
                <span :class="['text-[0.875rem]', 'font-semibold', 'leading-[1.35]', 'text-[hsl(var(--foreground))]']">{{ choice.title }}</span>
                <span v-if="choice.description" :class="['text-[0.8125rem]', 'leading-[1.45]', 'text-[hsl(var(--muted-foreground))]']">{{ choice.description }}</span>
              </span>
            </RadioGroupItem>
          </RadioGroupRoot>
        </fieldset>

        <!-- Step 2: any number of needs. Each is a checkbox and its own Tab stop. -->
        <fieldset v-else-if="step === 2" :class="['m-0', 'p-0', 'border-0']">
          <legend :class="legend">
            {{ labels.steps[1] }}
          </legend>
          <p :class="hint">
            {{ labels.needsHint }}
          </p>
          <CheckboxGroupRoot
            v-model="selected"
            :roving-focus="false"
            :class="['grid', 'grid-cols-[repeat(auto-fill,minmax(min(100%,13rem),1fr))]', 'gap-[0.625rem]']"
          >
            <CheckboxRoot
              v-for="choice in needs"
              :key="choice.id"
              :value="choice.id"
              :class="optionClasses(selected.includes(choice.id))"
            >
              <span :class="optionIcon" aria-hidden="true"><span :class="choice.icon" /></span>
              <span :class="['flex', 'flex-col', 'gap-0.5', 'min-w-0']">
                <span :class="['text-[0.875rem]', 'font-semibold', 'leading-[1.35]', 'text-[hsl(var(--foreground))]']">{{ choice.title }}</span>
                <span v-if="choice.description" :class="['text-[0.8125rem]', 'leading-[1.45]', 'text-[hsl(var(--muted-foreground))]']">{{ choice.description }}</span>
              </span>
              <span :class="['i-lucide-check', ...checkClasses(selected.includes(choice.id))]" aria-hidden="true" />
            </CheckboxRoot>
          </CheckboxGroupRoot>
        </fieldset>

        <!-- Step 3: the plan. -->
        <div v-else aria-live="polite">
          <div v-if="combination" :class="['flex', 'items-center', 'gap-[0.625rem]', 'mb-3.5', 'text-[1rem]', 'text-[hsl(var(--foreground))]']">
            <span :class="optionIcon" aria-hidden="true"><span :class="combination.icon" /></span>
            <strong>{{ combination.goal }}</strong>
          </div>

          <dl :class="['grid', 'grid-cols-[repeat(auto-fill,minmax(min(100%,13rem),1fr))]', 'gap-[0.75rem_1rem]', 'm-0']">
            <div>
              <dt :class="facts.dt">
                {{ labels.runtime }}
              </dt>
              <dd :class="facts.dd">
                <span v-for="runtime in runtimes" :key="runtime" :class="runtimeClasses(false)">
                  <RuntimeLogo :name="runtimeChips[runtime].logo" :size="16" aria-hidden="true" />
                  {{ runtimeChips[runtime].label }}
                </span>
              </dd>
            </div>
            <div v-for="setting in combination?.settings ?? []" :key="setting.label">
              <dt :class="facts.dt">
                {{ setting.label }}
              </dt>
              <dd :class="facts.dd">
                <span v-for="value in (Array.isArray(setting.value) ? setting.value : [setting.value])" :key="value" :class="chip">
                  <component :is="segment.code ? 'code' : 'span'" v-for="(segment, index) in segments(value)" :key="index" :class="segment.code ? chipCode : undefined">{{ segment.part }}</component>
                </span>
              </dd>
            </div>
            <div>
              <dt :class="facts.dt">
                {{ labels.preset }}
              </dt>
              <dd :class="facts.dd">
                <span :class="chip"><code :class="chipCode">charts/rc/examples/{{ plan.preset }}</code></span>
              </dd>
            </div>
          </dl>

          <!-- Both plan notes warn about a condition, so they carry the caution mark. -->
          <p
            v-for="note in plan.notes"
            :key="note"
            :class="[
              'flex',
              'gap-2',
              'mt-3.5',
              'mb-0',
              'px-3',
              'py-[0.625rem]',
              'rounded-[0.625rem]',
              'bg-[hsl(var(--rc-accent)/0.08)]',
              'text-[0.8125rem]',
              'leading-[1.5]',
              'text-[hsl(var(--foreground)/0.9)]!',
            ]"
          >
            <MarkIcon mark="partial" />
            <span><component :is="segment.code ? 'code' : 'span'" v-for="(segment, index) in segments(notes[note])" :key="index" :class="segment.code ? 'text-[0.75rem]!' : undefined">{{ segment.part }}</component></span>
          </p>

          <div :class="['mt-[1.125rem]']">
            <div :class="blockTitle">
              {{ labels.install }}
            </div>
            <pre :class="[...codeBlock, 'mt-2']"><code>helm upgrade --install rc oci://ghcr.io/nekomeowww/rc/charts/rc \
  --namespace rc-system --create-namespace \
  -f charts/rc/examples/{{ plan.preset }} \
  -f my-overrides.yaml</code></pre>
          </div>

          <div v-if="plan.values" :class="['mt-[1.125rem]']">
            <div :class="blockTitle">
              {{ labels.values }}
            </div>
            <p :class="hint">
              {{ labels.valuesHint }}
            </p>
            <pre :class="codeBlock"><code>{{ plan.values }}</code></pre>
          </div>

          <div :class="['mt-[1.125rem]']">
            <div :class="blockTitle">
              {{ labels.reading }}
            </div>
            <ol :class="['mt-2!', 'mb-0!', 'pl-[1.375rem]', 'text-[0.875rem]', 'leading-[1.6]']">
              <li v-for="(item, index) in plan.reading" :key="item" :class="index > 0 ? 'mt-1!' : undefined">
                <a
                  :href="resolveLink(reading[item].link)"
                  :class="[
                    'font-medium',
                    'text-[hsl(var(--rc-accent-text))]',
                    'underline',
                    'decoration-[hsl(var(--rc-accent)/0.35)]',
                    'underline-offset-[0.2em]',
                  ]"
                >{{ reading[item].title }}</a>
                <span v-if="reading[item].description" :class="readingDescription">{{ reading[item].description }}</span>
              </li>
            </ol>
          </div>
        </div>
      </div>
    </Transition>

    <footer :class="['flex', 'flex-wrap', 'items-center', 'justify-between', 'gap-3', 'mt-5', 'pt-4', 'border-t', 'border-t-[hsl(var(--border))]']">
      <p v-if="step < 3" :class="['flex', 'flex-wrap', 'items-center', 'gap-[0.375rem]', 'm-0', 'text-[0.8125rem]', 'text-[hsl(var(--muted-foreground))]!']">
        <span>{{ labels.summary }}</span>
        <span v-for="runtime in runtimes" :key="runtime" :class="runtimeClasses(true)">
          <RuntimeLogo :name="runtimeChips[runtime].logo" :size="14" aria-hidden="true" />
          {{ runtimeChips[runtime].label }}
        </span>
        <code :class="['text-[0.75rem]!']">{{ plan.preset }}</code>
      </p>
      <div :class="['flex', 'gap-2', 'ml-auto']">
        <button v-if="step > 1" type="button" :class="buttonClasses('default')" @click="go((step - 1) as Step)">
          <span class="i-lucide-arrow-left" aria-hidden="true" />
          {{ labels.back }}
        </button>
        <button v-if="role || selected.length" type="button" :class="buttonClasses('quiet')" @click="reset">
          <span class="i-lucide-rotate-ccw" aria-hidden="true" />
          {{ labels.reset }}
        </button>
        <button
          v-if="step < 3"
          type="button"
          :class="buttonClasses('primary')"
          :disabled="!role"
          @click="go((step + 1) as Step)"
        >
          {{ labels.next }}
          <span class="i-lucide-arrow-right" aria-hidden="true" />
        </button>
      </div>
    </footer>
  </section>
</template>
