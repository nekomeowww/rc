<script setup lang="ts">
import type { TreeNode } from './types'

import { computed, ref } from 'vue'

/*
 * An expandable file tree. The tree is flattened into the rows that are visible now, so
 * the markup stays one list and SSR renders the same rows as the first client render:
 * only directories marked `open` start expanded. Each directory row is a button with
 * `aria-expanded`, so Tab, Enter, and Space work without extra key handling.
 */
const props = withDefaults(defineProps<{
  nodes: TreeNode[]
  /** Accessible name of the tree. */
  label?: string
  expandLabel?: string
  collapseLabel?: string
}>(), {
  label: 'File tree',
  expandLabel: 'Expand all',
  collapseLabel: 'Collapse all',
})

interface Row {
  key: string
  node: TreeNode
  depth: number
  isDir: boolean
  isOpen: boolean
}

function walk(nodes: TreeNode[], parent: string, visit: (node: TreeNode, key: string) => void) {
  for (const node of nodes) {
    const key = `${parent}/${node.name}`
    visit(node, key)
    if (node.children)
      walk(node.children, key, visit)
  }
}

function initialOpen() {
  const keys = new Set<string>()
  walk(props.nodes, '', (node, key) => {
    if (node.open && node.children)
      keys.add(key)
  })

  return keys
}

const openKeys = ref(initialOpen())

const rows = computed(() => {
  const out: Row[] = []
  const add = (nodes: TreeNode[], parent: string, depth: number) => {
    for (const node of nodes) {
      const key = `${parent}/${node.name}`
      const isDir = !!node.children?.length
      const isOpen = isDir && openKeys.value.has(key)
      out.push({ key, node, depth, isDir, isOpen })
      if (isOpen)
        add(node.children!, key, depth + 1)
    }
  }
  add(props.nodes, '', 0)

  return out
})

function toggle(key: string) {
  const next = new Set(openKeys.value)
  if (next.has(key))
    next.delete(key)
  else
    next.add(key)
  openKeys.value = next
}

function expandAll() {
  const keys = new Set<string>()
  walk(props.nodes, '', (node, key) => {
    if (node.children?.length)
      keys.add(key)
  })
  openKeys.value = keys
}

function collapseAll() {
  openKeys.value = new Set()
}
</script>

<template>
  <div class="rc-tree not-prose">
    <div class="rc-tree-toolbar">
      <button type="button" class="rc-tree-action" @click="expandAll">
        <span class="i-lucide-chevrons-up-down" aria-hidden="true" />
        {{ expandLabel }}
      </button>
      <button type="button" class="rc-tree-action" @click="collapseAll">
        <span class="i-lucide-chevrons-down-up" aria-hidden="true" />
        {{ collapseLabel }}
      </button>
    </div>
    <TransitionGroup tag="ul" name="rc-tree-row" class="rc-tree-list" :aria-label="label">
      <li
        v-for="row in rows"
        :key="row.key"
        class="rc-tree-item"
      >
        <component
          :is="row.isDir ? 'button' : 'div'"
          :type="row.isDir ? 'button' : undefined"
          class="rc-tree-row"
          :class="{ 'is-dir': row.isDir, 'is-open': row.isOpen }"
          :aria-expanded="row.isDir ? row.isOpen : undefined"
          @click="row.isDir && toggle(row.key)"
        >
          <span v-for="level in row.depth" :key="level" class="rc-tree-guide" aria-hidden="true" />
          <span
            class="rc-tree-chevron"
            :class="row.isDir ? 'i-lucide-chevron-right' : ''"
            aria-hidden="true"
          />
          <span
            class="rc-tree-icon"
            :class="row.isDir ? (row.isOpen ? 'i-lucide-folder-open' : 'i-lucide-folder') : (row.node.name.endsWith('/') ? 'i-lucide-folder' : 'i-lucide-file-code')"
            aria-hidden="true"
          />
          <span class="rc-tree-name">{{ row.node.name }}</span>
          <span v-if="row.node.desc" class="rc-tree-desc">{{ row.node.desc }}</span>
        </component>
      </li>
    </TransitionGroup>
  </div>
</template>

<style scoped>
.rc-tree {
  margin: 1.5rem 0;
  border-radius: 0.875rem;
  /* No border: a soft surface like `Card.vue`. The toolbar rule only divides it inside. */
  background: hsl(var(--secondary) / 0.85);
  overflow: hidden;
}

.rc-tree-toolbar {
  display: flex;
  justify-content: flex-end;
  gap: 0.375rem;
  padding: 0.5rem 0.625rem;
  border-bottom: 1px solid hsl(var(--border) / 0.8);
}

.rc-tree-action {
  display: inline-flex;
  align-items: center;
  gap: 0.375rem;
  padding: 0.25rem 0.625rem;
  border: 0;
  border-radius: 999px;
  background: hsl(var(--background) / 0.8);
  font-size: 0.8125rem;
  color: hsl(var(--muted-foreground));
  transition: color 0.2s ease, background-color 0.2s ease;
}

.rc-tree-action:hover,
.rc-tree-action:focus-visible {
  background: hsl(var(--rc-accent) / 0.12);
  color: hsl(var(--rc-accent-text));
}

.rc-tree-action:focus-visible {
  outline: 2px solid hsl(var(--rc-accent));
  outline-offset: 2px;
}

.rc-tree-list {
  margin: 0;
  padding: 0.5rem 0.375rem;
  list-style: none;
  max-height: 36rem;
  overflow-y: auto;
}

.rc-tree-item {
  margin: 0;
  padding: 0;
}

.rc-tree-row {
  display: flex;
  align-items: center;
  gap: 0.375rem;
  width: 100%;
  min-height: 1.875rem;
  padding: 0.125rem 0.5rem;
  border-radius: 0.5rem;
  text-align: left;
  font-size: 0.875rem;
  line-height: 1.4;
}

.rc-tree-row.is-dir {
  cursor: pointer;
  transition: background-color 0.15s ease;
}

.rc-tree-row.is-dir:hover,
.rc-tree-row.is-dir:focus-visible {
  background: hsl(var(--rc-accent) / 0.08);
}

.rc-tree-row:focus-visible {
  outline: 2px solid hsl(var(--rc-accent) / 0.6);
  outline-offset: -2px;
}

.rc-tree-guide {
  flex: none;
  align-self: stretch;
  width: 1rem;
  margin-right: 0.125rem;
  border-left: 1px solid hsl(var(--border));
  margin-left: 0.4375rem;
}

.rc-tree-chevron {
  flex: none;
  width: 0.875rem;
  height: 0.875rem;
  color: hsl(var(--muted-foreground));
  transition: transform 0.2s ease;
}

.rc-tree-row.is-open .rc-tree-chevron {
  transform: rotate(90deg);
}

.rc-tree-icon {
  flex: none;
  width: 1rem;
  height: 1rem;
  color: hsl(var(--muted-foreground));
}

.rc-tree-row.is-dir .rc-tree-icon {
  color: hsl(var(--rc-accent-text));
}

.rc-tree-name {
  flex: none;
  font-family: var(--vp-font-family-mono, ui-monospace, monospace);
  font-size: 0.8125rem;
  font-weight: 600;
  color: hsl(var(--foreground));
}

.rc-tree-desc {
  min-width: 0;
  margin-left: 0.5rem;
  overflow: hidden;
  color: hsl(var(--muted-foreground));
  text-overflow: ellipsis;
  white-space: nowrap;
}

@media (max-width: 640px) {
  .rc-tree-row {
    flex-wrap: wrap;
  }

  .rc-tree-desc {
    flex-basis: 100%;
    margin-left: 0;
    padding-left: 2.25rem;
    white-space: normal;
  }
}

.rc-tree-row-enter-active {
  transition: opacity 0.18s ease-out, transform 0.18s ease-out;
}

.rc-tree-row-enter-from {
  opacity: 0;
  transform: translateY(-3px);
}

@media (prefers-reduced-motion: reduce) {
  .rc-tree-action,
  .rc-tree-row.is-dir,
  .rc-tree-chevron,
  .rc-tree-row-enter-active {
    transition: none;
  }
}
</style>

<style>
/* Unscoped: dark mode is a class on `<html>`. */
.dark .rc-tree {
  background: hsl(var(--secondary) / 0.55);
}
</style>
