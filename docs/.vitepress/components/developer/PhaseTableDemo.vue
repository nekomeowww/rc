<script setup lang="ts">
import type { PhaseCondition } from './phaseTable'
import type { PhaseDemoLabels } from './types'

import { computed, reactive } from 'vue'
import { useI18n } from 'vue-i18n'

import { deriveReady, planPhaseRows } from './phaseTable'

/*
 * A small simulation of the reconcilex quick-start table (pkg/k8s/reconcilex/README.md, see
 * `phaseTable.ts`). The reader flips each Observe result and sees which Act steps run, the
 * condition each phase writes, and the derived Ready.
 */
const props = defineProps<{
  labels?: Partial<PhaseDemoLabels>
}>()

const { t } = useI18n()

const text = computed<PhaseDemoLabels>(() => ({
  phase: t('rc.developer.phase-table-demo.phase'),
  observation: t('rc.developer.phase-table-demo.observation'),
  act: t('rc.developer.phase-table-demo.act'),
  condition: t('rc.developer.phase-table-demo.condition'),
  healthy: t('rc.developer.phase-table-demo.healthy'),
  unhealthy: t('rc.developer.phase-table-demo.unhealthy'),
  runs: t('rc.developer.phase-table-demo.runs'),
  blocked: t('rc.developer.phase-table-demo.blocked'),
  noAct: t('rc.developer.phase-table-demo.no-act'),
  needs: t('rc.developer.phase-table-demo.needs'),
  notCounted: t('rc.developer.phase-table-demo.not-counted'),
  ready: t('rc.developer.phase-table-demo.ready'),
  reset: t('rc.developer.phase-table-demo.reset'),
  caption: t('rc.developer.phase-table-demo.caption'),
  ...props.labels,
}))

const healthy = reactive({
  ImageResolved: true,
  PodReady: true,
  Outdated: true,
})

const rows = computed(() => planPhaseRows(healthy))
const ready = computed(() => deriveReady(rows.value))

function reset() {
  healthy.ImageResolved = true
  healthy.PodReady = true
  healthy.Outdated = true
}

/*
 * NOTICE: `!` marks the utilities that must beat the `.docs-article` table and inline code
 * rules in `theme/rc.css`, which have a higher specificity than one class.
 */
const thClasses = [
  '!py-2.5 !px-3.5',
  '!border-b !border-b-[hsl(var(--border)/0.8)]',
  'text-left',
  '!text-[0.75rem] font-semibold',
  '!text-muted-foreground',
]

const tdClasses = ['!py-3 !px-3.5', 'align-top']
// Thin rules only divide the rows.
const bodyTdClasses = [...tdClasses, '!border-b !border-b-[hsl(var(--border)/0.8)]']
const footTdClasses = [...tdClasses, 'bg-[hsl(var(--rc-accent)/0.05)]']

const focusClasses = ['focus-visible:[outline:2px_solid_hsl(var(--rc-accent)/0.6)]', 'focus-visible:outline-offset-2']

function conditionCodeClasses(cond: PhaseCondition) {
  return [
    '!py-[0.0625rem] !px-1.5',
    '!border-0',
    '!rounded-md',
    '!text-[0.8125rem]',
    'whitespace-nowrap',
    ...(cond.ok
      ? ['!bg-[hsl(var(--rc-accent)/0.12)]', '!text-[hsl(var(--rc-accent-text))]']
      : ['!bg-muted-foreground/16', '!text-foreground']),
    '[transition:background-color_0.2s_ease,color_0.2s_ease]',
    'motion-reduce:transition-none',
  ]
}

const conditionClasses = ['flex flex-wrap items-center gap-1.5']
const reasonClasses = ['text-[0.8125rem]', 'text-muted-foreground']
const messageClasses = ['mt-1', 'text-[0.75rem]', 'text-muted-foreground']
</script>

<template>
  <figure
    :class="[
      'not-prose',
      'my-6',
      'rounded-[0.875rem]',
      // No outer border: a soft surface like `Card.vue`. Thin rules only divide the rows.
      'bg-secondary/85 dark:bg-secondary/55',
      'overflow-hidden',
    ]"
  >
    <div class="overflow-x-auto">
      <table :class="['table w-full', 'm-0', 'border-0 !border-collapse', 'text-[0.875rem]']">
        <thead>
          <tr>
            <th :class="thClasses">
              {{ text.phase }}
            </th>
            <th :class="thClasses">
              {{ text.observation }}
            </th>
            <th :class="thClasses">
              {{ text.act }}
            </th>
            <th :class="thClasses">
              {{ text.condition }}
            </th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="row in rows" :key="row.name">
            <td :class="bodyTdClasses">
              <div :class="['[font-family:var(--vp-font-family-mono,ui-monospace,monospace)]', 'font-semibold', 'text-foreground']">
                {{ row.name }}
              </div>
              <div :class="['flex flex-wrap gap-y-1 gap-x-2.5', 'mt-1', 'text-[0.75rem]', 'text-muted-foreground']">
                <span v-if="row.needs">{{ text.needs }} <code>{{ row.needs }}</code></span>
                <span v-if="row.falseIsHealthy"><code>FalseIsHealthy</code></span>
                <span v-if="!row.counts">{{ text.notCounted }}</span>
              </div>
            </td>
            <td :class="bodyTdClasses">
              <button
                type="button"
                :class="[
                  'inline-flex items-center gap-1.5',
                  'py-1 px-2.5',
                  'border-0',
                  'rounded-full',
                  'text-[0.8125rem] font-medium',
                  'whitespace-nowrap',
                  healthy[row.name]
                    ? 'bg-[hsl(var(--rc-accent)/0.14)] text-[hsl(var(--rc-accent-text))]'
                    : 'bg-muted-foreground/12 text-foreground',
                  ...focusClasses,
                  '[transition:background-color_0.2s_ease,color_0.2s_ease]',
                  'motion-reduce:transition-none',
                ]"
                :aria-pressed="!healthy[row.name]"
                @click="healthy[row.name] = !healthy[row.name]"
              >
                <span :class="healthy[row.name] ? 'i-lucide-circle-check' : 'i-lucide-circle-alert'" aria-hidden="true" />
                {{ healthy[row.name] ? text.healthy : text.unhealthy }}
              </button>
            </td>
            <td :class="bodyTdClasses">
              <span
                v-if="!row.hasAct"
                :class="['inline-flex items-center gap-1.5', 'text-[0.8125rem]', 'whitespace-nowrap', 'text-muted-foreground', 'italic']"
              >{{ text.noAct }}</span>
              <span
                v-else
                :class="[
                  'inline-flex items-center gap-1.5',
                  'text-[0.8125rem] font-semibold',
                  'whitespace-nowrap',
                  row.act === 'runs' ? 'text-[hsl(var(--rc-accent-text))]' : 'text-foreground',
                ]"
              >
                <span :class="row.act === 'runs' ? 'i-lucide-play' : 'i-lucide-pause'" aria-hidden="true" />
                {{ row.act === 'runs' ? text.runs : text.blocked }}
              </span>
            </td>
            <td :class="bodyTdClasses">
              <div :class="conditionClasses">
                <code :class="conditionCodeClasses(row.cond)">{{ row.name }}={{ row.cond.status }}</code>
                <span :class="reasonClasses">{{ row.cond.reason }}</span>
              </div>
              <div v-if="row.cond.message" :class="messageClasses">
                {{ row.cond.message }}
              </div>
            </td>
          </tr>
        </tbody>
        <tfoot>
          <tr>
            <td colspan="3" :class="[...footTdClasses, 'font-semibold', 'text-foreground']">
              <!-- UnoCSS icons set no `display`, and an inline span ignores the icon's width. -->
              <span :class="['i-lucide-sigma', 'inline-block', 'mr-1.5', 'align-[-0.125em]', 'text-[hsl(var(--rc-accent-text))]']" aria-hidden="true" />
              {{ text.ready }}
            </td>
            <td :class="footTdClasses">
              <div :class="conditionClasses" aria-live="polite">
                <code :class="conditionCodeClasses(ready)">Ready={{ ready.status }}</code>
                <span :class="reasonClasses">{{ ready.reason }}</span>
              </div>
              <div v-if="ready.message" :class="messageClasses">
                {{ ready.message }}
              </div>
            </td>
          </tr>
        </tfoot>
      </table>
    </div>
    <figcaption
      :class="[
        'flex flex-wrap items-center justify-between gap-2',
        'py-2 px-3.5',
        'border-t border-border/80',
        'text-[0.8125rem]',
        'text-muted-foreground',
      ]"
    >
      <span>{{ text.caption }}</span>
      <button
        type="button"
        :class="[
          'inline-flex items-center gap-1.5',
          'py-0.5 px-2',
          'rounded-full',
          'text-muted-foreground hover:text-[hsl(var(--rc-accent-text))]',
          ...focusClasses,
          '[transition:color_0.2s_ease]',
          'motion-reduce:transition-none',
        ]"
        @click="reset"
      >
        <span class="i-lucide-rotate-ccw" aria-hidden="true" />
        {{ text.reset }}
      </button>
    </figcaption>
  </figure>
</template>
