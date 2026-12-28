<script setup lang="ts">
import type { RuntimeLogoName } from '../logos/RuntimeLogo.vue'
import type { MarkItem } from '../shared/marks'

import MarkList from '../shared/MarkList.vue'
import SummaryCard from '../shared/SummaryCard.vue'
import SummaryCardGrid from '../shared/SummaryCardGrid.vue'

/** One isolation level: what sits between a Workspace process and the host kernel. */
export interface IsolationLevel {
  title: string
  /** What separates the process from the host, such as "Linux namespaces and cgroups". */
  boundary: string
  runtimes: Array<{ logo: RuntimeLogoName, label: string }>
  /** What the level keeps apart from the host. `covered: false` marks what it does not. */
  isolates: Array<{ text: string, covered: boolean }>
  /** What the level costs. */
  costs: string[]
}

defineProps<{
  levels: IsolationLevel[]
  labels: {
    /** Accessible name of the list. */
    caption: string
    isolates: string
    costs: string
    /** Screen reader words for the isolates marks. */
    covered: string
    notCovered: string
  }
}>()

function isolates(level: IsolationLevel): MarkItem[] {
  return level.isolates.map(item => ({ mark: item.covered ? 'yes' : 'no', text: item.text }))
}

function costs(level: IsolationLevel): MarkItem[] {
  return level.costs.map(text => ({ mark: 'partial', text }))
}
</script>

<template>
  <SummaryCardGrid :label="labels.caption" ordered>
    <SummaryCard
      v-for="(level, index) in levels"
      :key="level.title"
      :title="level.title"
      :subtitle="level.boundary"
      :chips="level.runtimes"
      :level="index + 1"
      :levels="levels.length"
      :tint="index + 1"
    >
      <MarkList
        :title="labels.isolates"
        :items="isolates(level)"
        :labels="{ yes: labels.covered, no: labels.notCovered }"
      />
      <MarkList :title="labels.costs" :items="costs(level)" />
    </SummaryCard>
  </SummaryCardGrid>
</template>
