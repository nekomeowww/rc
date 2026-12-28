<script setup lang="ts">
import type { CardSurface } from './card-classes'

import { computed } from 'vue'

import { usePageLink } from '../composables/use-page-link'
import {
  cardArrowClasses,
  cardBadgeClasses,
  cardHeadClasses,
  cardKindClasses,
  cardRootClasses,
  cardSurfaceClasses,
  cardTitleClasses,
} from './card-classes'

const props = withDefaults(defineProps<{
  /**
   * An UnoCSS icon class, such as `i-lucide-box`. Several classes separated by spaces
   * (`i-devicon-nodejs i-devicon-python`) render side by side.
   */
  icon?: string
  title: string
  /**
   * Page the card opens. A relative Markdown path (`components.md`, `../guide/rcctl.md`,
   * `crds/README.md`) resolves against the current page like a Markdown link; an absolute
   * site path or a URL is used as is.
   */
  link?: string
  /** A small muted label above the title, such as `Runtime` or `For developers`. */
  kind?: string
  /** Short labels after the title, such as `['Experimental', 'Headless']`. */
  badges?: string[]
  /** What the card sits on: the page (`soft`) or a neutral panel (`panel`). */
  surface?: CardSurface
}>(), {
  surface: 'soft',
})

const { href, isExternal } = usePageLink(() => props.link)
const icons = computed(() => props.icon?.split(/\s+/).filter(Boolean) ?? [])

const rootClasses = computed(() => [
  // `rc-card` and `is-link` stay for `theme/rc.css`: the hover outline and the article link rule.
  'rc-card',
  ...href.value ? ['is-link', 'group/card'] : [],
  ...cardRootClasses,
  ...cardSurfaceClasses[props.surface].rest,
  ...href.value ? cardSurfaceClasses[props.surface].link : [],
])
</script>

<template>
  <component
    :is="href ? 'a' : 'div'"
    :href="href"
    :target="isExternal ? '_blank' : undefined"
    :rel="isExternal ? 'noreferrer' : undefined"
    :class="rootClasses"
  >
    <span :class="cardHeadClasses">
      <span
        v-if="icons.length"
        :class="[
          'inline-flex',
          'flex-none',
          'items-center',
          'justify-center',
          'gap-1',
          'min-w-5',
          'h-[1.375rem]',
          'text-[1.125rem]',
          'leading-none',
          'text-[hsl(var(--rc-accent-text))]',
        ]"
        aria-hidden="true"
      >
        <span v-for="name in icons" :key="name" :class="name" />
      </span>
      <span :class="cardTitleClasses(!!href)">
        {{ title }}
        <template v-if="!kind">
          <span v-for="(label, index) in badges" :key="label" :class="cardBadgeClasses(index, true)">{{ label }}</span>
        </template>
      </span>
      <span v-if="href" :class="cardArrowClasses(isExternal)" aria-hidden="true" />
    </span>
    <!-- With a kind label, the badges sit beside it, so a narrow title keeps one line. -->
    <span v-if="kind" :class="cardKindClasses">
      {{ kind }}
      <span v-for="(label, index) in badges" :key="label" :class="cardBadgeClasses(index, false)">{{ label }}</span>
    </span>
    <div
      v-if="$slots.default"
      :class="[
        'text-[0.875rem]',
        'leading-[1.6]',
        'text-muted-foreground',
        '[&_p]:m-0',
        '[&_p+p]:mt-2',
        // NOTICE: `!` because `theme/rc.css` sizes inline code with `.docs-article :not(pre) > code`,
        // which outranks a utility. A grid can set `--rc-card-code` for the code in its cards.
        '[&_code]:[font-size:var(--rc-card-code,0.8125rem)]!',
      ]"
    >
      <slot />
    </div>
  </component>
</template>
