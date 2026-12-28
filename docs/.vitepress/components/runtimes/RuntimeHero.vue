<script setup lang="ts">
import type { RuntimePage } from '../deploy/plan'
import type { RuntimeLogoName } from '../logos/RuntimeLogo.vue'
import type { Mark, MarkItem } from '../shared/marks'
import type { CapabilityRowId } from './capabilities'

import { computed } from 'vue'

import RuntimeLogo from '../logos/RuntimeLogo.vue'
import MarkList from '../shared/MarkList.vue'
import { segments } from '../shared/marks'
import { capabilityMark } from './capabilities'

/**
 * One line of the summary. `id` names a row of the matrix on "Choose a Runtime", and the
 * mark comes from that row in `capabilities.ts`, so the runtime page and the matrix agree.
 * `mark` overrides it only where the line names a requirement instead of the row's verdict,
 * such as "Needs `/dev/kvm`" for the "No `/dev/kvm`" row.
 */
export interface RuntimeHeroItem {
  id: CapabilityRowId
  /** Words in backticks render as code. */
  text: string
  mark?: Mark
}

/**
 * The block at the top of a runtime page: the runtime's mark, what kind of runtime it is,
 * its maturity, the RuntimeClass names it matches, and checked, closed, and caution lines a
 * reader can compare across runtime pages.
 */
const props = defineProps<{
  logo: RuntimeLogoName
  runtime: RuntimePage
  /** What kind of runtime it is, such as "User-space kernel". */
  kind: string
  badges?: string[]
  /** The RuntimeClass names the preset matches, after `runtimeClassLabel`. Backticks render as code. */
  runtimeClass?: string
  runtimeClassLabel?: string
  items: RuntimeHeroItem[]
  /** Screen reader words of the marks, such as "Supported:". */
  labels?: Partial<Record<Mark, string>>
}>()

const lines = computed<MarkItem[]>(() => props.items.map(item => ({
  mark: item.mark ?? capabilityMark(item.id, props.runtime) ?? 'unknown',
  text: item.text,
})))
</script>

<template>
  <div
    :class="[
      'not-prose',
      'flex',
      'flex-col',
      'gap-4',
      'mt-5',
      'mb-7',
      'px-5',
      'py-[1.125rem]',
      'rounded-[1.125rem]',
      'bg-[hsl(var(--secondary)/0.85)]',
      'dark:bg-[hsl(var(--secondary)/0.55)]',
    ]"
  >
    <div :class="['flex', 'items-center', 'gap-[0.875rem]']">
      <span :class="['inline-flex', 'flex-none', 'items-center', 'justify-center', 'w-14', 'h-14', 'rounded-[0.875rem]', 'bg-[hsl(var(--background)/0.85)]']">
        <RuntimeLogo :name="logo" :size="44" />
      </span>
      <span :class="['flex', 'flex-col', 'gap-1', 'min-w-0']">
        <span :class="['flex', 'flex-wrap', 'items-center', 'gap-[0.375rem]', 'text-[0.9375rem]', 'font-semibold', 'text-[hsl(var(--foreground))]']">
          {{ kind }}
          <span
            v-for="badge in badges"
            :key="badge"
            :class="['px-2', 'py-[0.0625rem]', 'rounded-[999px]', 'bg-[hsl(var(--rc-accent)/0.12)]', 'text-[0.75rem]', 'font-medium', 'text-[hsl(var(--rc-accent-text))]']"
          >{{ badge }}</span>
        </span>
        <span
          v-if="runtimeClass"
          :class="['flex', 'flex-wrap', 'items-baseline', 'gap-[0.25rem_0.375rem]', 'text-[0.8125rem]', 'leading-[1.5]', 'text-[hsl(var(--muted-foreground))]']"
        >
          <span v-if="runtimeClassLabel">{{ runtimeClassLabel }}</span>
          <!-- NOTICE: `!` because `.docs-article :not(pre) > code` in `theme/rc.css` outranks one class. -->
          <component :is="segment.code ? 'code' : 'span'" v-for="(segment, index) in segments(runtimeClass)" :key="index" :class="segment.code ? 'text-[0.75rem]!' : undefined">{{ segment.part }}</component>
        </span>
      </span>
    </div>
    <MarkList
      :class="['pt-[0.875rem]', 'border-t', 'border-t-[hsl(var(--border)/0.7)]']"
      :items="lines"
      :labels="labels"
      columns="15rem"
    />
  </div>
</template>
