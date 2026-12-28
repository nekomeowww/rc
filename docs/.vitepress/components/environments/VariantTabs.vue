<script setup lang="ts">
// Tabs for variants of the same step, such as a CPU and a GPU version of a file. Each child
// is a `<VariantTab label="...">` with Markdown inside, one per entry of `labels`. Tab groups
// with the same `group` switch together, so choosing `GPU (CUDA)` once shows that variant
// in every step.
import { TabsIndicator, TabsList, TabsRoot, TabsTrigger } from 'reka-ui'
import { computed, ref } from 'vue'

import { sharedSelections } from './selections'

const props = defineProps<{
  /** The tab labels, in order. The first one is selected at first. */
  labels: string[]
  /** Tab groups with the same name share their selection on the page. */
  group?: string
}>()

const local = ref<string>()

const selected = computed<string | undefined>({
  get: () => {
    const value = props.group ? sharedSelections[props.group] : local.value
    return value && props.labels.includes(value) ? value : props.labels[0]
  },
  set: (value) => {
    if (props.group)
      sharedSelections[props.group] = value
    else
      local.value = value
  },
})
</script>

<template>
  <TabsRoot
    v-model="selected"
    :class="['my-4']"
    :unmount-on-hide="false"
  >
    <!--
      A segmented control instead of an underlined strip: the triggers sit on one soft surface
      (like `Card.vue`), and the active one gets an accent-tinted pill that slides between them.
    -->
    <TabsList
      :class="[
        'relative',
        'inline-flex flex-wrap gap-0.5',
        'max-w-full',
        'p-1',
        'rounded-xl',
        'bg-secondary/85 dark:bg-secondary/55',
      ]"
      :aria-label="group"
    >
      <TabsIndicator
        :class="[
          'absolute top-1 bottom-1 left-0',
          'w-[var(--reka-tabs-indicator-size)]',
          'rounded-lg',
          'bg-[hsl(var(--rc-accent)/0.14)]',
          '[transform:translateX(var(--reka-tabs-indicator-position))]',
          '[transition:width_0.2s_ease,transform_0.2s_ease]',
          'motion-reduce:transition-none',
        ]"
      />
      <TabsTrigger
        v-for="label in labels"
        :key="label"
        :value="label"
        :class="[
          'relative z-1',
          'px-3 py-1.5',
          'rounded-lg',
          'border-0',
          'bg-transparent',
          'text-[0.875rem] font-medium',
          'text-muted-foreground',
          'data-[state=inactive]:hover:text-foreground',
          'data-[state=active]:text-[hsl(var(--rc-accent-text))]',
          'cursor-pointer',
          '[transition:color_0.15s_ease]',
          'motion-reduce:transition-none',
          'focus-visible:[outline:2px_solid_hsl(var(--rc-accent)/0.6)]',
          'focus-visible:outline-offset-[-2px]',
        ]"
      >
        {{ label }}
      </TabsTrigger>
    </TabsList>
    <slot />
  </TabsRoot>
</template>
