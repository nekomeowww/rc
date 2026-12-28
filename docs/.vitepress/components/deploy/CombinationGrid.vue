<script setup lang="ts">
import type { RuntimeLogoName } from '../logos/RuntimeLogo.vue'
import type { CombinationId, Runtime } from './plan'

import { segments } from '../shared/marks'
import SummaryCard from '../shared/SummaryCard.vue'
import SummaryCardGrid from '../shared/SummaryCardGrid.vue'
import { combinationSpecs } from './plan'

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

const runtimes: Record<Runtime, { logo: RuntimeLogoName, label: string }> = {
  runc: { logo: 'runc', label: 'runc' },
  gvisor: { logo: 'gvisor', label: 'gVisor' },
  kata: { logo: 'kata-containers', label: 'Kata CLH' },
}

function values(value: string | string[]) {
  return Array.isArray(value) ? value : [value]
}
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
      :chips="combinationSpecs[combination.id].runtimes.map(runtime => runtimes[runtime])"
      :chips-label="runtimeLabel"
    >
      <dl class="rc-combo-settings">
        <div v-for="setting in combination.settings" :key="setting.label">
          <dt>{{ setting.label }}</dt>
          <dd>
            <span v-for="value in values(setting.value)" :key="value" class="rc-combo-chip">
              <component :is="segment.code ? 'code' : 'span'" v-for="(segment, index) in segments(value)" :key="index">{{ segment.part }}</component>
            </span>
          </dd>
        </div>
      </dl>
    </SummaryCard>
  </SummaryCardGrid>
</template>

<style scoped>
.rc-combo-settings {
  display: flex;
  flex-direction: column;
  gap: 0.625rem;
  margin: 0;
}

.rc-combo-settings dt {
  margin-bottom: 0.3125rem;
  font-size: 0.75rem;
  font-weight: 600;
  color: hsl(var(--muted-foreground) / 0.85);
}

.rc-combo-settings dd {
  display: flex;
  flex-wrap: wrap;
  gap: 0.375rem;
  margin: 0;
}

.rc-combo-chip {
  display: inline-block;
  padding: 0.125rem 0.5rem;
  border-radius: 0.375rem;
  background: hsl(var(--background) / 0.8);
  font-size: 0.8125rem;
  line-height: 1.5;
  color: hsl(var(--foreground) / 0.85);
}

/* The chip is the surface; the inline-code frame of the theme would double it. */
.rc-combo-chip code {
  padding: 0;
  border: 0;
  background: none;
  font-size: 0.75rem;
}
</style>
