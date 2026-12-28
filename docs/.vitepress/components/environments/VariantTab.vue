<script setup lang="ts">
// One panel of a `<VariantTabs>`. Its Markdown body shows when the tab with the same label is
// selected.
import { TabsContent } from 'reka-ui'

defineProps<{
  /** One of the `labels` of the enclosing `<VariantTabs>`, such as `CPU`. */
  label: string
}>()
</script>

<template>
  <TabsContent :value="label" class="rc-variant-panel">
    <slot />
  </TabsContent>
</template>
