<script setup lang="ts">
import { useData } from 'vitepress'
import { computed } from 'vue'

import CopyCommand from './CopyCommand.vue'

// A checklist of what must be ready before a task. Each child is a `<Prerequisite>`:
//
//   <Prerequisites check="rcctl doctor">
//   <Prerequisite title="rc is installed" command="kubectl get crd workspaces.workspaces.rc.ayaka.io">
//
//   The CRDs come with the Helm chart. See [Installation](deploy/installation.md).
//
//   </Prerequisite>
//   </Prerequisites>
const props = defineProps<{
  /**
   * An optional command that checks every item at once, shown under the list with a copy
   * button. Write several lines as one attribute without blank lines.
   */
  check?: string
  /** The label above `check`. Defaults to "Check everything" in the page's language. */
  checkTitle?: string
}>()

const { lang } = useData()

const checkLabel = computed(() => props.checkTitle ?? (lang.value.startsWith('zh') ? '一次检查全部' : 'Check everything'))
</script>

<template>
  <div class="rc-prereqs not-prose">
    <ul class="rc-prereqs-list">
      <slot />
    </ul>
    <div v-if="check" class="rc-prereqs-check">
      <div class="rc-prereqs-check-title">
        <span class="i-lucide-square-terminal" aria-hidden="true" />
        {{ checkLabel }}
      </div>
      <CopyCommand :command="check" />
    </div>
  </div>
</template>

<style>
/* No border: a soft surface like `Card.vue`. Unscoped so the dark variant can follow `<html>`. */
.rc-prereqs {
  margin: 1.25rem 0 1.75rem;
  padding: 1.125rem;
  border-radius: 0.875rem;
  background-color: hsl(var(--secondary) / 0.85);
}

.dark .rc-prereqs {
  background-color: hsl(var(--secondary) / 0.55);
}

/* The article's list rules (`ul` margin, `li + li` spacing) outrank single classes, so the
   list and its items name the box too; the box padding alone sets the inset. */
.rc-prereqs .rc-prereqs-list,
.rc-prereqs .rc-prereqs-list > li {
  margin: 0;
}

.rc-prereqs-list {
  display: flex;
  flex-direction: column;
  gap: 0.875rem;
  margin: 0;
  padding: 0;
  list-style: none;
}

.rc-prereqs-check {
  margin-top: 1rem;
  padding-top: 0.875rem;
  border-top: 1px solid hsl(var(--border) / 0.7);
}

.rc-prereqs-check-title {
  display: flex;
  align-items: center;
  gap: 0.5rem;
  font-weight: 600;
  font-size: 0.875rem;
  line-height: 1.375rem;
  color: hsl(var(--foreground));
}

.rc-prereqs-check-title > span {
  font-size: 1rem;
  color: hsl(var(--rc-accent-text));
}

@media (max-width: 640px) {
  .rc-prereqs {
    padding: 0.875rem;
  }
}
</style>
