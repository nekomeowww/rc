<script setup lang="ts">
import { useData } from 'vitepress'
import { computed } from 'vue'

import { isExternalLink, resolveLink } from '../shared/resolveLink'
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

const { page } = useData()

const href = computed(() => props.link ? resolveLink(props.link, page.value.relativePath) : undefined)
const isExternal = computed(() => !!props.link && isExternalLink(props.link))
</script>

<template>
  <li class="rc-prereq">
    <span class="rc-prereq-icon i-mingcute-check-circle-line" aria-hidden="true" />
    <div class="rc-prereq-content">
      <div class="rc-prereq-title">
        <a
          v-if="href"
          :href="href"
          :target="isExternal ? '_blank' : undefined"
          :rel="isExternal ? 'noreferrer' : undefined"
        >{{ title }}</a>
        <template v-else>
          {{ title }}
        </template>
      </div>
      <!-- The slot holds one short line of Markdown: why it is needed, or a link to set it up. -->
      <div v-if="$slots.default" class="rc-prereq-body">
        <slot />
      </div>
      <CopyCommand v-if="command" :command="command" />
    </div>
  </li>
</template>

<style>
/* Unscoped: the slot holds rendered Markdown, which scoped styles do not reach. */
.rc-prereq {
  display: flex;
  gap: 0.75rem;
  margin: 0;
  padding: 0;
}

.rc-prereq-icon {
  flex: none;
  /* Centres the icon on the title's first line. */
  margin-top: 0.1875rem;
  font-size: 1.125rem;
  color: hsl(var(--rc-accent-text));
}

.rc-prereq-content {
  flex: 1;
  min-width: 0;
}

.rc-prereq-title {
  font-weight: 600;
  font-size: 0.9375rem;
  line-height: 1.5rem;
  color: hsl(var(--foreground));
}

.rc-prereq-title a,
.rc-prereq-body a {
  color: hsl(var(--foreground));
  text-decoration: underline;
  text-decoration-color: hsl(var(--rc-accent) / 0.4);
  text-underline-offset: 3px;
  transition: color 0.2s ease, text-decoration-color 0.2s ease;
}

.rc-prereq-body a {
  font-weight: 500;
}

.rc-prereq-title a:hover,
.rc-prereq-body a:hover {
  color: hsl(var(--rc-accent-text));
  text-decoration-color: currentColor;
}

.rc-prereq-body {
  margin-top: 0.125rem;
  font-size: 0.875rem;
  line-height: 1.6;
  color: hsl(var(--muted-foreground));
}

.rc-prereq-body p {
  margin: 0;
}

.rc-prereq-body p + p {
  margin-top: 0.375rem;
}

.rc-prereq-body code {
  font-size: 0.8125rem;
}

@media (prefers-reduced-motion: reduce) {
  .rc-prereq-title a,
  .rc-prereq-body a {
    transition: none;
  }
}
</style>
