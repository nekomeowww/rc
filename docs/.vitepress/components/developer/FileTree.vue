<script setup lang="ts">
import type { TreeItemSelectEvent } from 'reka-ui'

import type { TreeEntry } from './fileTree'
import type { TreeNode } from './types'

import { TreeItem, TreeRoot } from 'reka-ui'
import { computed, ref, TransitionGroup } from 'vue'
import { useI18n } from 'vue-i18n'

import { collectDirKeys, toTreeEntries } from './fileTree'

/*
 * An expandable file tree on reka-ui's Tree: one list of the rows that are visible now, so
 * SSR renders the same rows as the first client render: only directories marked `open`
 * start expanded. The tree keeps one row in the Tab order; the arrow keys move between rows
 * and open or close directories, and Enter, Space, or a click toggles a directory.
 */
const props = defineProps<{
  nodes: TreeNode[]
  /** Accessible name of the tree. */
  label?: string
  expandLabel?: string
  collapseLabel?: string
}>()

const { t } = useI18n()

const entries = computed(() => toTreeEntries(props.nodes))
const expanded = ref(collectDirKeys(entries.value, entry => !!entry.node.open))

function toggle(key: string) {
  expanded.value = expanded.value.includes(key)
    ? expanded.value.filter(other => other !== key)
    : [...expanded.value, key]
}

// The tree has no selection. A click toggles a directory through reka's own toggle; Enter
// and Space only select, so they toggle here, as the directory buttons did before.
function onSelect(event: TreeItemSelectEvent<TreeEntry>, entry: TreeEntry) {
  event.preventDefault()
  if (entry.children && event.detail.originalEvent.type === 'keydown')
    toggle(entry.key)
}

function rowIcon(entry: TreeEntry, isExpanded: boolean) {
  if (entry.children)
    return isExpanded ? 'i-lucide-folder-open' : 'i-lucide-folder'

  return entry.node.name.endsWith('/') ? 'i-lucide-folder' : 'i-lucide-file-code'
}

const actionClasses = [
  'inline-flex items-center gap-1.5',
  'py-1 px-2.5',
  'border-0',
  'rounded-full',
  'bg-background/80',
  'text-[0.8125rem]',
  'text-muted-foreground',
  'hover:bg-[hsl(var(--rc-accent)/0.12)] hover:text-[hsl(var(--rc-accent-text))]',
  'focus-visible:bg-[hsl(var(--rc-accent)/0.12)] focus-visible:text-[hsl(var(--rc-accent-text))]',
  'focus-visible:[outline:2px_solid_hsl(var(--rc-accent))] focus-visible:outline-offset-2',
  '[transition:color_0.2s_ease,background-color_0.2s_ease]',
  'motion-reduce:transition-none',
]
</script>

<!--
  NOTICE: `!` marks the utilities that must beat the `.docs-article` list rules in
  `theme/rc.css`, which have the same specificity and load after UnoCSS.
-->
<template>
  <div
    :class="[
      'not-prose',
      'my-6',
      'rounded-[0.875rem]',
      // No border: a soft surface like `Card.vue`. The toolbar rule only divides it inside.
      'bg-secondary/85 dark:bg-secondary/55',
      'overflow-hidden',
    ]"
  >
    <div :class="['flex justify-end gap-1.5', 'py-2 px-2.5', 'border-b border-border/80']">
      <button type="button" :class="actionClasses" @click="expanded = collectDirKeys(entries)">
        <span class="i-lucide-chevrons-up-down" aria-hidden="true" />
        {{ expandLabel ?? t('rc.developer.file-tree.expand-all') }}
      </button>
      <button type="button" :class="actionClasses" @click="expanded = []">
        <span class="i-lucide-chevrons-down-up" aria-hidden="true" />
        {{ collapseLabel ?? t('rc.developer.file-tree.collapse-all') }}
      </button>
    </div>
    <TreeRoot
      v-slot="{ flattenItems }"
      v-model:expanded="expanded"
      :items="entries"
      :get-key="(entry: TreeEntry) => entry.key"
      :get-children="(entry: TreeEntry) => entry.children"
      :as="TransitionGroup"
      tag="ul"
      enter-active-class="[transition:opacity_0.18s_ease-out,transform_0.18s_ease-out] motion-reduce:transition-none"
      enter-from-class="opacity-0 [transform:translateY(-3px)]"
      :class="['!m-0', 'py-2 px-1.5', 'list-none', 'max-h-[36rem] overflow-y-auto']"
      :aria-label="label ?? t('rc.developer.file-tree.label')"
    >
      <TreeItem
        v-for="item in flattenItems"
        :key="item._id"
        v-slot="{ isExpanded }"
        v-bind="item.bind"
        :class="[
          'flex items-center gap-1.5',
          'w-full min-h-[1.875rem]',
          '!m-0 py-0.5 px-2',
          'rounded-lg',
          'text-left text-[0.875rem] leading-[1.4]',
          'max-[640px]:flex-wrap',
          'focus-visible:[outline:2px_solid_hsl(var(--rc-accent)/0.6)] focus-visible:outline-offset-[-2px]',
          ...(item.hasChildren
            ? [
                'cursor-pointer',
                'hover:bg-[hsl(var(--rc-accent)/0.08)] focus-visible:bg-[hsl(var(--rc-accent)/0.08)]',
                '[transition:background-color_0.15s_ease]',
                'motion-reduce:transition-none',
              ]
            : []),
        ]"
        @select="(event: TreeItemSelectEvent<TreeEntry>) => onSelect(event, item.value)"
      >
        <span
          v-for="level in item.level - 1"
          :key="level"
          :class="['flex-none self-stretch', 'w-4 mr-0.5 ml-[0.4375rem]', 'border-l border-border']"
          aria-hidden="true"
        />
        <span
          :class="[
            item.hasChildren ? 'i-lucide-chevron-right' : '',
            'flex-none',
            'size-[0.875rem]',
            'text-muted-foreground',
            isExpanded ? '[transform:rotate(90deg)]' : '',
            '[transition:transform_0.2s_ease]',
            'motion-reduce:transition-none',
          ]"
          aria-hidden="true"
        />
        <span
          :class="[
            rowIcon(item.value, isExpanded),
            'flex-none',
            'size-4',
            item.hasChildren ? 'text-[hsl(var(--rc-accent-text))]' : 'text-muted-foreground',
          ]"
          aria-hidden="true"
        />
        <span
          :class="[
            'flex-none',
            '[font-family:var(--vp-font-family-mono,ui-monospace,monospace)]',
            'text-[0.8125rem] font-semibold',
            'text-foreground',
          ]"
        >{{ item.value.node.name }}</span>
        <span
          v-if="item.value.node.desc"
          :class="[
            'min-w-0',
            'ml-2',
            'overflow-hidden text-ellipsis whitespace-nowrap',
            'text-muted-foreground',
            'max-[640px]:basis-full max-[640px]:ml-0 max-[640px]:pl-9 max-[640px]:whitespace-normal',
          ]"
        >{{ item.value.node.desc }}</span>
      </TreeItem>
    </TreeRoot>
  </div>
</template>
