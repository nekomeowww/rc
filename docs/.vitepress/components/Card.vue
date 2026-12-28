<script setup lang="ts">
import { useData } from 'vitepress'
import { computed } from 'vue'

import { isExternalLink, resolveLink } from './shared/resolveLink'

const props = defineProps<{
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
}>()

const { page } = useData()

const href = computed(() => props.link ? resolveLink(props.link, page.value.relativePath) : undefined)
const icons = computed(() => props.icon?.split(/\s+/).filter(Boolean) ?? [])
const isExternal = computed(() => !!props.link && isExternalLink(props.link))
</script>

<template>
  <component
    :is="href ? 'a' : 'div'"
    :href="href"
    :target="isExternal ? '_blank' : undefined"
    :rel="isExternal ? 'noreferrer' : undefined"
    class="rc-card"
    :class="{ 'is-link': !!href }"
  >
    <span class="rc-card-head">
      <span v-if="icons.length" class="rc-card-icon" aria-hidden="true">
        <span v-for="name in icons" :key="name" :class="name" />
      </span>
      <span class="rc-card-title">
        {{ title }}
        <template v-if="!kind">
          <span v-for="label in badges" :key="label" class="rc-card-badge">{{ label }}</span>
        </template>
      </span>
      <span v-if="href" class="rc-card-arrow" :class="isExternal ? 'i-lucide-arrow-up-right' : 'i-lucide-arrow-right'" aria-hidden="true" />
    </span>
    <!-- With a kind label, the badges sit beside it, so a narrow title keeps one line. -->
    <span v-if="kind" class="rc-card-kind">
      {{ kind }}
      <span v-for="label in badges" :key="label" class="rc-card-badge">{{ label }}</span>
    </span>
    <div v-if="$slots.default" class="rc-card-body">
      <slot />
    </div>
  </component>
</template>

<style scoped>
/*
 * No border: a soft surface a little off the page colour marks the card, and a link card
 * deepens it and turns its title and arrow to the accent on hover. The icon, title, and
 * arrow share one row and one vertical centre; the grid stretches cards in a row to one
 * height.
 */
.rc-card {
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
  height: 100%;
  padding: 1rem 1.125rem 1.125rem;
  border-radius: 0.875rem;
  background-color: hsl(var(--secondary) / 0.85);
  color: inherit;
  text-decoration: none;
  transition: background-color 0.2s ease, var(--rc-outline-transition);
}

.rc-card.is-link:hover,
.rc-card.is-link:focus-visible {
  background-color: hsl(var(--rc-accent) / 0.1);
}

/*
 * The row is as tall as one title line, and the icon and arrow are centred on that line,
 * so they stay level with the first line when a long title wraps.
 */
.rc-card-head {
  display: flex;
  align-items: flex-start;
  gap: 0.625rem;
}

.rc-card-icon {
  display: inline-flex;
  flex: none;
  align-items: center;
  justify-content: center;
  gap: 0.25rem;
  min-width: 1.25rem;
  height: 1.375rem;
  font-size: 1.125rem;
  line-height: 1;
  color: hsl(var(--rc-accent-text));
}

.rc-card-title {
  flex: 1;
  min-width: 0;
  font-weight: 600;
  font-size: 0.96875rem;
  line-height: 1.375rem;
  color: hsl(var(--foreground));
  transition: color 0.2s ease;
}

.rc-card.is-link:hover .rc-card-title,
.rc-card.is-link:focus-visible .rc-card-title {
  color: hsl(var(--rc-accent-text));
}

.rc-card-badge {
  display: inline-block;
  margin-left: 0.375rem;
  padding: 0 0.4375rem;
  border-radius: 999px;
  background: hsl(var(--rc-accent) / 0.12);
  color: hsl(var(--rc-accent-text));
  font-size: 0.6875rem;
  font-weight: 600;
  line-height: 1.25rem;
  vertical-align: 0.0625rem;
}

.rc-card-badge + .rc-card-badge {
  background: hsl(var(--muted));
  color: hsl(var(--muted-foreground));
}

.rc-card-arrow {
  flex: none;
  margin-top: 0.1875rem;
  font-size: 1rem;
  color: hsl(var(--muted-foreground) / 0.7);
  transition: transform 0.2s ease, color 0.2s ease;
}

.rc-card.is-link:hover .rc-card-arrow,
.rc-card.is-link:focus-visible .rc-card-arrow {
  color: hsl(var(--rc-accent-text));
  transform: translateX(3px);
}

.rc-card-kind {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.25rem 0.375rem;
  font-size: 0.78125rem;
  line-height: 1.3;
  color: hsl(var(--muted-foreground));
}

.rc-card-kind .rc-card-badge {
  margin-left: 0;
}

.rc-card-body {
  font-size: 0.875rem;
  line-height: 1.6;
  color: hsl(var(--muted-foreground));
}

.rc-card-body :deep(p) {
  margin: 0;
}

.rc-card-body :deep(p + p) {
  margin-top: 0.5rem;
}

.rc-card-body :deep(code) {
  font-size: 0.8125rem;
}

@media (prefers-reduced-motion: reduce) {
  .rc-card,
  .rc-card-title,
  .rc-card-arrow {
    transition: none;
  }

  .rc-card.is-link:hover .rc-card-arrow {
    transform: none;
  }
}
</style>

<style>
/* Unscoped: dark mode is a class on `<html>`, outside this component. */
.dark .rc-card {
  background-color: hsl(var(--secondary) / 0.55);
}

.dark .rc-card.is-link:hover,
.dark .rc-card.is-link:focus-visible {
  background-color: hsl(var(--rc-accent) / 0.12);
}
</style>
