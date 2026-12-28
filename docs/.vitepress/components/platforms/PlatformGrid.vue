<script setup lang="ts">
import type { Mark, MarkItem } from '../shared/marks'

import BacktickText from '../BacktickText.vue'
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
</script>

<template>
  <!-- `--rc-card-code` sizes the inline code inside the cards' bodies (see `Card.vue`). -->
  <div
    :class="[
      'not-prose',
      'grid',
      'grid-cols-[repeat(auto-fill,minmax(min(100%,var(--rc-platform-min,16rem)),1fr))]',
      'gap-3.5',
      'mt-6',
      'mb-8',
      '[--rc-card-code:0.75rem]',
    ]"
    :style="min ? { '--rc-platform-min': min } : undefined"
  >
    <Card
      v-for="platform in platforms"
      :key="platform.title"
      :icon="platform.icon"
      :title="platform.title"
      :link="platform.link"
      :badges="platform.badges"
    >
      <div v-if="platform.tags?.length" :class="['flex', 'flex-wrap', 'gap-1.5', 'mb-2.5']">
        <!--
          A chip on the card's tinted surface: the page colour, no outline.
          NOTICE: `!` because `theme/rc.css` styles inline code with a selector that outranks a utility.
        -->
        <code
          v-for="tag in platform.tags"
          :key="tag"
          :class="[
            'py-[0.0625rem]!',
            'px-[0.4375rem]!',
            'border-0!',
            'rounded-md!',
            'bg-background/80!',
          ]"
        >{{ tag }}</code>
      </div>
      <p>
        <BacktickText :text="platform.summary" />
      </p>
      <dl
        v-if="platform.facts?.length"
        :class="[
          'flex',
          'flex-col',
          'gap-2',
          'mt-3',
          'mb-0',
          'mx-0',
          'pt-3',
          'border-t',
          'border-border',
        ]"
      >
        <div v-for="fact in platform.facts" :key="fact.label">
          <dt :class="['text-[0.75rem]', 'font-semibold', 'text-muted-foreground/85']">
            {{ fact.label }}
          </dt>
          <dd :class="['mx-0', 'mb-0', 'mt-0.5', 'text-[0.8125rem]', 'leading-[1.5]', 'text-foreground/85']">
            <BacktickText :text="fact.value" />
          </dd>
        </div>
      </dl>
      <MarkList
        v-if="platform.items?.length"
        :class="[
          'mt-3',
          'pt-3',
          'border-t',
          'border-[hsl(var(--border)/0.7)]',
        ]"
        :items="platform.items"
        :labels="markLabels"
      />
    </Card>
  </div>
</template>
