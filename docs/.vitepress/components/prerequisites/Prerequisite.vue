<script setup lang="ts">
import { usePageLink } from '../../composables/use-page-link'
import { slottedLinkClasses } from '../card-classes'
import CopyCommand from './CopyCommand.vue'

const props = defineProps<{
  /** What must be ready, as a short phrase: `rc is installed`, `A GPU node`. */
  title: string
  /**
   * An optional read-only shell command that shows whether the item is ready. It gets a
   * copy button. Write several lines as one attribute without blank lines.
   */
  command?: string
  /**
   * An optional page the title links to, resolved like `Card`'s `link`. Prefer a Markdown
   * link in the slot: VitePress checks those for dead links, but not component props.
   */
  link?: string
}>()

const { href, isExternal } = usePageLink(() => props.link)
</script>

<template>
  <!-- NOTICE: `!` on the margin because the article's `li + li` rule in `theme/rc.css` outranks a utility. -->
  <li :class="['flex', 'gap-3', 'm-0!', 'p-0']">
    <span
      :class="[
        'i-mingcute-check-circle-line',
        'flex-none',
        // Centres the icon on the title's first line.
        'mt-[0.1875rem]',
        'text-[1.125rem]',
        'text-[hsl(var(--rc-accent-text))]',
      ]"
      aria-hidden="true"
    />
    <div :class="['flex-1', 'min-w-0']">
      <div :class="['font-semibold', 'text-[0.9375rem]', 'leading-6', 'text-foreground']">
        <a
          v-if="href"
          :href="href"
          :target="isExternal ? '_blank' : undefined"
          :rel="isExternal ? 'noreferrer' : undefined"
          :class="[
            'text-foreground',
            'underline',
            'decoration-[hsl(var(--rc-accent)/0.4)]',
            'underline-offset-[3px]',
            '[transition:color_0.2s_ease,text-decoration-color_0.2s_ease]',
            'motion-reduce:transition-none',
            'hover:text-[hsl(var(--rc-accent-text))]',
            'hover:decoration-current',
          ]"
        >{{ title }}</a>
        <template v-else>
          {{ title }}
        </template>
      </div>
      <!-- The slot holds one short line of Markdown: why it is needed, or a link to set it up. -->
      <div
        v-if="$slots.default"
        :class="[
          'mt-0.5',
          'text-[0.875rem]',
          'leading-[1.6]',
          'text-muted-foreground',
          '[&_p]:m-0',
          '[&_p+p]:mt-1.5',
          '[&_code]:text-[0.8125rem]',
          ...slottedLinkClasses,
        ]"
      >
        <slot />
      </div>
      <CopyCommand v-if="command" :command="command" />
    </div>
  </li>
</template>
