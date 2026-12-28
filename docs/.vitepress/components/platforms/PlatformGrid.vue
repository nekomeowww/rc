<script setup lang="ts">
import type { Mark, MarkItem } from '../shared/marks'

import Card from '../Card.vue'
import MarkList from '../shared/MarkList.vue'

/** One labelled fact of a platform target, such as how its Pods run. */
export interface PlatformFact {
  label: string
  /** Plain text. Words in backticks render as inline code. */
  value: string
}

export interface Platform {
  /** An UnoCSS icon class, usually an `i-mingcute-*` OS or runtime icon. */
  icon: string
  title: string
  /** Relative Markdown link of the setup page. */
  link?: string
  /** Maturity labels, such as `['Experimental', 'Headless']`. */
  badges?: string[]
  /** Short identifiers shown as chips, such as `spec.os: darwin`. */
  tags?: string[]
  summary: string
  facts?: PlatformFact[]
  /** Supported, unsupported, and caution lines (see `shared/marks.ts`). */
  items?: MarkItem[]
}

defineProps<{
  platforms: Platform[]
  /** Minimum card width before the grid wraps, as a CSS length. */
  min?: string
  /** Screen reader words of the marks, such as "Supported:". */
  markLabels?: Partial<Record<Mark, string>>
}>()

/** Splits text on backticks so that odd segments render as `<code>`. */
function segments(text: string) {
  return text.split('`').map((part, index) => ({ part, code: index % 2 === 1 }))
}
</script>

<template>
  <div class="rc-platforms not-prose" :style="min ? { '--rc-platform-min': min } : undefined">
    <Card
      v-for="platform in platforms"
      :key="platform.title"
      :icon="platform.icon"
      :title="platform.title"
      :link="platform.link"
      :badges="platform.badges"
    >
      <div v-if="platform.tags?.length" class="rc-platforms-tags">
        <code v-for="tag in platform.tags" :key="tag" class="rc-platforms-tag">{{ tag }}</code>
      </div>
      <p class="rc-platforms-summary">
        <component :is="segment.code ? 'code' : 'span'" v-for="(segment, index) in segments(platform.summary)" :key="index">{{ segment.part }}</component>
      </p>
      <dl v-if="platform.facts?.length" class="rc-platforms-facts">
        <div v-for="fact in platform.facts" :key="fact.label" class="rc-platforms-fact">
          <dt>{{ fact.label }}</dt>
          <dd>
            <component :is="segment.code ? 'code' : 'span'" v-for="(segment, index) in segments(fact.value)" :key="index">{{ segment.part }}</component>
          </dd>
        </div>
      </dl>
      <MarkList v-if="platform.items?.length" class="rc-platforms-items" :items="platform.items" :labels="markLabels" />
    </Card>
  </div>
</template>

<style scoped>
.rc-platforms {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(min(100%, var(--rc-platform-min, 16rem)), 1fr));
  gap: 0.875rem;
  margin: 1.5rem 0 2rem;
}

.rc-platforms-tags {
  display: flex;
  flex-wrap: wrap;
  gap: 0.375rem;
  margin-bottom: 0.625rem;
}

.rc-platforms-tag {
  padding: 0.0625rem 0.4375rem;
  border: 0;
  border-radius: 0.375rem;
  /* A chip on the card's tinted surface: the page colour, no outline. */
  background: hsl(var(--background) / 0.8);
  font-size: 0.75rem;
}

.rc-platforms-summary {
  margin: 0;
}

.rc-platforms-facts {
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
  margin: 0.75rem 0 0;
  padding-top: 0.75rem;
  border-top: 1px solid hsl(var(--border));
}

.rc-platforms-fact dt {
  font-size: 0.75rem;
  font-weight: 600;
  color: hsl(var(--muted-foreground) / 0.85);
}

.rc-platforms-fact dd {
  margin: 0.125rem 0 0;
  font-size: 0.8125rem;
  line-height: 1.5;
  color: hsl(var(--foreground) / 0.85);
}

.rc-platforms-items {
  margin-top: 0.75rem;
  padding-top: 0.75rem;
  border-top: 1px solid hsl(var(--border) / 0.7);
}

.rc-platforms code {
  font-size: 0.75rem;
}
</style>
