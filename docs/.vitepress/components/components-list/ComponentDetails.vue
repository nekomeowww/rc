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

const labelClasses = ['block', 'text-[0.75rem] font-semibold', 'text-muted-foreground']
const codeClasses = ['!text-[0.75rem]']
const linkClasses = [
  'inline-flex items-center gap-1.5',
  'text-[hsl(var(--rc-accent-text))]',
  'no-underline hover:underline hover:underline-offset-2',
]
const linkIconClasses = ['flex-none', 'text-[0.875rem]']

function sourceURL(path: string) {
  return `${props.sourceBase}/${path.replace(/\/$/, '')}`
}
</script>

<!--
  NOTICE: `!` marks the utilities that must beat the `.docs-article` list and inline code rules
  in `theme/rc.css`, which have the same or higher specificity and load after UnoCSS.
-->
<template>
  <div>
    <dl :class="['flex flex-col gap-2.5', 'mt-1 mb-0 mx-0']">
      <div>
        <dt :class="labelClasses">
          {{ labels.does }}
        </dt>
        <dd :class="['mt-0.5 mb-0 mx-0', 'text-foreground/85']"><component :is="segment.code ? 'code' : 'span'" v-for="(segment, index) in splitCode(item.does)" :key="index" :class="segment.code ? codeClasses : undefined">{{ segment.part }}</component></dd>
      </div>
      <div>
        <dt :class="labelClasses">
          {{ labels.talks }}
        </dt>
        <dd :class="['mt-0.5 mb-0 mx-0', 'text-foreground/85']"><component :is="segment.code ? 'code' : 'span'" v-for="(segment, index) in splitCode(item.talks)" :key="index" :class="segment.code ? codeClasses : undefined">{{ segment.part }}</component></dd>
      </div>
    </dl>
    <div :class="['mt-3 pt-3', 'border-t border-border']">
      <span :class="labelClasses">{{ labels.readMore }}</span>
      <ul :class="['!mt-1 !mb-0 mx-0', 'p-0', 'list-none', '[&>li+li]:!mt-0.5']">
        <li v-for="entry in item.links" :key="entry.link">
          <a
            :class="linkClasses"
            :href="href(entry.link)"
            :target="isExternalLink(entry.link) ? '_blank' : undefined"
            :rel="isExternalLink(entry.link) ? 'noreferrer' : undefined"
          >
            <span :class="['i-lucide-arrow-right', ...linkIconClasses]" aria-hidden="true" />{{ entry.text }}
          </a>
        </li>
        <li>
          <a :class="linkClasses" :href="sourceURL(item.path)" target="_blank" rel="noreferrer">
            <span :class="['i-mingcute-github-line', ...linkIconClasses]" aria-hidden="true" />{{ labels.source }}: <code :class="codeClasses">{{ item.path }}</code>
          </a>
        </li>
      </ul>
    </div>
  </div>
</template>
