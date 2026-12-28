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
    class="rc-variant-tabs"
    :unmount-on-hide="false"
  >
    <TabsList class="rc-variant-list" :aria-label="group">
      <TabsIndicator class="rc-variant-indicator" />
      <TabsTrigger
        v-for="label in labels"
        :key="label"
        :value="label"
        class="rc-variant-trigger"
      >
        {{ label }}
      </TabsTrigger>
    </TabsList>
    <slot />
  </TabsRoot>
</template>

<style>
.rc-variant-tabs {
  margin: 1rem 0;
}

/*
 * A segmented control instead of an underlined strip: the triggers sit on one soft surface
 * (like `Card.vue`), and the active one gets an accent-tinted pill that slides between them.
 */
.rc-variant-list {
  position: relative;
  display: inline-flex;
  flex-wrap: wrap;
  gap: 0.125rem;
  max-width: 100%;
  padding: 0.25rem;
  border-radius: 0.75rem;
  background: hsl(var(--secondary) / 0.85);
}

.dark .rc-variant-list {
  background: hsl(var(--secondary) / 0.55);
}

.rc-variant-trigger {
  position: relative;
  z-index: 1;
  padding: 0.375rem 0.75rem;
  border-radius: 0.5rem;
  border: 0;
  background: transparent;
  color: hsl(var(--muted-foreground));
  font-size: 0.875rem;
  font-weight: 500;
  cursor: pointer;
  transition: color 0.15s ease;
}

.rc-variant-trigger:hover {
  color: hsl(var(--foreground));
}

.rc-variant-trigger[data-state='active'] {
  color: hsl(var(--rc-accent-text));
}

.rc-variant-trigger:focus-visible {
  outline: 2px solid hsl(var(--rc-accent) / 0.6);
  outline-offset: -2px;
}

.rc-variant-indicator {
  position: absolute;
  top: 0.25rem;
  bottom: 0.25rem;
  left: 0;
  width: var(--reka-tabs-indicator-size);
  border-radius: 0.5rem;
  background: hsl(var(--rc-accent) / 0.14);
  transform: translateX(var(--reka-tabs-indicator-position));
  transition: width 0.2s ease, transform 0.2s ease;
}

.rc-variant-panel > :first-child {
  margin-top: 0.75rem;
}

.rc-variant-panel[hidden] {
  display: none;
}

@media (prefers-reduced-motion: reduce) {
  .rc-variant-trigger,
  .rc-variant-indicator {
    transition: none;
  }
}
</style>
