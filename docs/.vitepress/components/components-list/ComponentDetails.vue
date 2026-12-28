<script setup lang="ts">
import type { ComponentGridLabels, ComponentItem } from './types'

import { useData } from 'vitepress'

import { isExternalLink, resolveLink } from '../shared/resolveLink'
import { splitCode } from './types'

/*
 * The details of one component: what it does, what it talks to, and where to read more.
 * The Components page grid and its diagram both show it in a DetailPopover.
 */
const props = defineProps<{
  item: ComponentItem
  labels: ComponentGridLabels
  /** Base URL of repository paths, such as `https://github.com/<org>/<repo>/tree/main`. */
  sourceBase: string
}>()

const { page } = useData()

function href(link: string) {
  return resolveLink(link, page.value.relativePath)
}

function sourceURL(path: string) {
  return `${props.sourceBase}/${path.replace(/\/$/, '')}`
}
</script>

<template>
  <div class="rc-cl-details">
    <dl class="rc-cl-facts">
      <div>
        <dt>{{ labels.does }}</dt>
        <dd><component :is="segment.code ? 'code' : 'span'" v-for="(segment, index) in splitCode(item.does)" :key="index">{{ segment.part }}</component></dd>
      </div>
      <div>
        <dt>{{ labels.talks }}</dt>
        <dd><component :is="segment.code ? 'code' : 'span'" v-for="(segment, index) in splitCode(item.talks)" :key="index">{{ segment.part }}</component></dd>
      </div>
    </dl>
    <div class="rc-cl-links">
      <span class="rc-cl-label">{{ labels.readMore }}</span>
      <ul>
        <li v-for="entry in item.links" :key="entry.link">
          <a
            :href="href(entry.link)"
            :target="isExternalLink(entry.link) ? '_blank' : undefined"
            :rel="isExternalLink(entry.link) ? 'noreferrer' : undefined"
          >
            <span class="i-lucide-arrow-right" aria-hidden="true" />{{ entry.text }}
          </a>
        </li>
        <li>
          <a :href="sourceURL(item.path)" target="_blank" rel="noreferrer">
            <span class="i-mingcute-github-line" aria-hidden="true" />{{ labels.source }}: <code>{{ item.path }}</code>
          </a>
        </li>
      </ul>
    </div>
  </div>
</template>

<style scoped>
.rc-cl-facts {
  display: flex;
  flex-direction: column;
  gap: 0.625rem;
  margin: 0.25rem 0 0;
}

.rc-cl-facts dt,
.rc-cl-label {
  display: block;
  font-size: 0.75rem;
  font-weight: 600;
  color: hsl(var(--muted-foreground));
}

.rc-cl-facts dd {
  margin: 0.125rem 0 0;
  color: hsl(var(--foreground) / 0.85);
}

.rc-cl-links {
  margin-top: 0.75rem;
  padding-top: 0.75rem;
  border-top: 1px solid hsl(var(--border));
}

.rc-cl-links ul {
  margin: 0.25rem 0 0;
  padding: 0;
  list-style: none;
}

.rc-cl-links li + li {
  margin-top: 0.125rem;
}

.rc-cl-links a {
  display: inline-flex;
  align-items: center;
  gap: 0.375rem;
  color: hsl(var(--rc-accent-text));
  text-decoration: none;
}

.rc-cl-links a:hover {
  text-decoration: underline;
  text-underline-offset: 2px;
}

.rc-cl-links a > span[aria-hidden] {
  flex: none;
  font-size: 0.875rem;
}

.rc-cl-details code {
  font-size: 0.75rem;
}
</style>
