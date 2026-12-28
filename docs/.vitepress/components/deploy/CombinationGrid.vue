<script setup lang="ts">
import type { CombinationId } from './plan'

import { segments } from '../shared/marks'
import SummaryCard from '../shared/SummaryCard.vue'
import SummaryCardGrid from '../shared/SummaryCardGrid.vue'
import { combinationSpecs, runtimeChips } from './plan'

/** One labelled setting of a combination. Several values render as separate chips. */
export interface CombinationSetting {
  label: string
  /** Plain text. Words in backticks render as inline code. */
  value: string | string[]
}

/** The words of one combination. Its runtimes and Helm preset come from `plan.ts`. */
export interface Combination {
  id: CombinationId
  icon: string
  /** The goal, such as "Untrusted agents, no Docker". */
  goal: string
  settings: CombinationSetting[]
}

defineProps<{
  /** Screen reader words before the runtime chips, such as "Runtime". */
  runtimeLabel: string
  /** Words before the Helm preset in the subtitle, such as "Start from". */
  presetLabel: string
  combinations: Combination[]
}>()

function values(value: string | string[]) {
  return Array.isArray(value) ? value : [value]
}

// NOTICE: `!` because `.docs-article :not(pre) > code` in `theme/rc.css` outranks one class.
// The chip is the surface; the inline-code frame of the theme would double it.
const chipCode = ['p-0!', 'border-0!', 'bg-transparent!', 'text-[0.75rem]!']
</script>

<!--
  The same card as the isolation levels on "Choose a Runtime" (`shared/SummaryCard.vue`): the
  goal, the Helm preset as the subtitle, the runtimes as chips, and the settings under the
  divider. The grid lines the chips and the divider up across a row of cards.
-->
<template>
  <SummaryCardGrid min="15rem">
    <SummaryCard
      v-for="combination in combinations"
      :key="combination.id"
      :icon="combination.icon"
      :title="combination.goal"
      :subtitle="`${presetLabel} \`${combinationSpecs[combination.id].preset}\``"
      :chips="combinationSpecs[combination.id].runtimes.map(runtime => runtimeChips[runtime])"
      :chips-label="runtimeLabel"
    >
      <dl :class="['flex', 'flex-col', 'gap-[0.625rem]', 'm-0']">
        <div v-for="setting in combination.settings" :key="setting.label">
          <dt :class="['mb-[0.3125rem]', 'text-[0.75rem]', 'font-semibold', 'text-[hsl(var(--muted-foreground)/0.85)]']">
            {{ setting.label }}
          </dt>
          <dd :class="['flex', 'flex-wrap', 'gap-[0.375rem]', 'm-0']">
            <span
              v-for="value in values(setting.value)"
              :key="value"
              :class="[
                'inline-block',
                'px-2',
                'py-0.5',
                'rounded-[0.375rem]',
                'bg-[hsl(var(--background)/0.8)]',
                'text-[0.8125rem]',
                'leading-[1.5]',
                'text-[hsl(var(--foreground)/0.85)]',
              ]"
            >
              <component :is="segment.code ? 'code' : 'span'" v-for="(segment, index) in segments(value)" :key="index" :class="segment.code ? chipCode : undefined">{{ segment.part }}</component>
            </span>
          </dd>
        </div>
      </dl>
    </SummaryCard>
  </SummaryCardGrid>
</template>
