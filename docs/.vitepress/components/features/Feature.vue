<script setup lang="ts">
import type { RuntimeLogoName } from '../logos/RuntimeLogo.vue'
import type { Mark, MarkItem } from '../shared/marks'

import { useData } from 'vitepress'
import { computed } from 'vue'

import RuntimeLogo from '../logos/RuntimeLogo.vue'
import MarkList from '../shared/MarkList.vue'
import { isExternalLink, resolveLink } from '../shared/resolveLink'

export type FeatureTone =
  | 'violet'
  | 'amber'
  | 'emerald'
  | 'cyan'
  | 'blue'
  | 'rose'
  | 'fuchsia'
  | 'lime'
  | 'orange'
  | 'sky'
  | 'zinc'

const props = defineProps<{
  /** An UnoCSS icon class, such as `i-lucide-git-branch` or `i-mingcute-linux-fill`. */
  icon?: string
  /** A runtime's own mark instead of an icon. */
  logo?: RuntimeLogoName
  title: string
  /** A small muted label above the title, such as `Runtime` or `Platform`. */
  kind?: string
  /** Page the item opens: a relative Markdown path, an absolute site path, or a URL. */
  link?: string
  /** Short labels after the title, such as `['Experimental', 'Headless']`. */
  badges?: string[]
  /** Colour of the icon. Defaults to the rc violet. */
  tone?: FeatureTone
  /** Supported, unsupported, and caution lines under the body (see `shared/marks.ts`). */
  items?: MarkItem[]
  /** Screen reader words of the marks, such as "Supported:". */
  markLabels?: Partial<Record<Mark, string>>
}>()

const { page } = useData()

const href = computed(() => props.link ? resolveLink(props.link, page.value.relativePath) : undefined)
const isExternal = computed(() => !!props.link && isExternalLink(props.link))
</script>

<template>
  <component
    :is="href ? 'a' : 'div'"
    :href="href"
    :target="isExternal ? '_blank' : undefined"
    :rel="isExternal ? 'noreferrer' : undefined"
    class="rc-feature"
    :class="[`rc-tone-${tone ?? 'violet'}`, { 'is-link': !!href }]"
  >
    <span class="rc-feature-head">
      <span class="rc-feature-mark" aria-hidden="true">
        <RuntimeLogo v-if="logo" :name="logo" :size="22" />
        <span v-else-if="icon" :class="icon" />
      </span>
      <span class="rc-feature-title">
        {{ title }}
        <template v-if="!kind">
          <span v-for="label in badges" :key="label" class="rc-feature-badge">{{ label }}</span>
        </template>
      </span>
      <span v-if="href" class="rc-feature-arrow" :class="isExternal ? 'i-lucide-arrow-up-right' : 'i-lucide-arrow-right'" aria-hidden="true" />
    </span>
    <!-- With a kind label, the badges sit beside it, so a narrow title keeps one line. -->
    <span v-if="kind" class="rc-feature-kind">
      {{ kind }}
      <span v-for="label in badges" :key="label" class="rc-feature-badge">{{ label }}</span>
    </span>
    <span v-if="$slots.default" class="rc-feature-body">
      <slot />
    </span>
    <MarkList v-if="items?.length" class="rc-feature-items" :items="items" :labels="markLabels" />
  </component>
</template>

<style>
/*
 * Like `Card.vue`: no border, a soft surface a little off the page colour, and on hover a
 * deeper accent tint with the accent on the title and arrow. The mark, title, and arrow
 * share one row and one vertical centre. Unscoped, so the tone colours can switch with
 * `.dark` on `<html>`; each tone sets a hue and a saturation factor for the icon.
 */
.rc-tone-violet { --rc-tone-h: 262; --rc-tone-s: 1; }
.rc-tone-amber { --rc-tone-h: 38; --rc-tone-s: 1; }
.rc-tone-emerald { --rc-tone-h: 155; --rc-tone-s: 0.8; }
.rc-tone-cyan { --rc-tone-h: 188; --rc-tone-s: 0.9; }
.rc-tone-blue { --rc-tone-h: 217; --rc-tone-s: 1; }
.rc-tone-rose { --rc-tone-h: 347; --rc-tone-s: 0.9; }
.rc-tone-fuchsia { --rc-tone-h: 292; --rc-tone-s: 0.85; }
.rc-tone-lime { --rc-tone-h: 84; --rc-tone-s: 0.8; }
.rc-tone-orange { --rc-tone-h: 24; --rc-tone-s: 1; }
.rc-tone-sky { --rc-tone-h: 199; --rc-tone-s: 0.95; }
.rc-tone-zinc { --rc-tone-h: 240; --rc-tone-s: 0.08; }

.rc-feature {
  --rc-tone-fg: hsl(var(--rc-tone-h) calc(var(--rc-tone-s) * 70%) 42%);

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

.dark .rc-feature {
  --rc-tone-fg: hsl(var(--rc-tone-h) calc(var(--rc-tone-s) * 85%) 70%);

  background-color: hsl(var(--secondary) / 0.55);
}

.rc-feature.is-link:hover,
.rc-feature.is-link:focus-visible {
  background-color: hsl(var(--rc-accent) / 0.1);
}

/*
 * The row is as tall as one title line, and the icon and arrow are centred on that line,
 * so they stay level with the first line when a long title wraps.
 */
.rc-feature-head {
  display: flex;
  align-items: flex-start;
  gap: 0.625rem;
}

.rc-feature-mark {
  display: inline-flex;
  flex: none;
  align-items: center;
  justify-content: center;
  width: 1.375rem;
  height: 1.375rem;
  font-size: 1.1875rem;
  line-height: 1;
  color: var(--rc-tone-fg);
  transition: transform 0.3s cubic-bezier(0.34, 1.56, 0.64, 1);
}

.rc-feature.is-link:hover .rc-feature-mark {
  transform: scale(1.1);
}

.rc-feature-title {
  flex: 1;
  min-width: 0;
  font-weight: 600;
  font-size: 0.96875rem;
  line-height: 1.375rem;
  color: hsl(var(--foreground));
  transition: color 0.2s ease;
}

.rc-feature.is-link:hover .rc-feature-title,
.rc-feature.is-link:focus-visible .rc-feature-title {
  color: hsl(var(--rc-accent-text));
}

.rc-feature-badge {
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

.rc-feature-badge + .rc-feature-badge {
  background: hsl(var(--muted));
  color: hsl(var(--muted-foreground));
}

.rc-feature-arrow {
  flex: none;
  margin-top: 0.1875rem;
  font-size: 1rem;
  color: hsl(var(--muted-foreground) / 0.7);
  transition: transform 0.2s ease, color 0.2s ease;
}

.rc-feature.is-link:hover .rc-feature-arrow,
.rc-feature.is-link:focus-visible .rc-feature-arrow {
  color: hsl(var(--rc-accent-text));
  transform: translateX(3px);
}

.rc-feature-kind {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.25rem 0.375rem;
  font-size: 0.78125rem;
  line-height: 1.3;
  color: hsl(var(--muted-foreground));
}

.rc-feature-kind .rc-feature-badge {
  margin-left: 0;
}

.rc-feature-body {
  font-size: 0.875rem;
  line-height: 1.55;
  color: hsl(var(--muted-foreground));
}

.rc-feature-items {
  margin-top: 0.125rem;
  padding-top: 0.625rem;
  border-top: 1px solid hsl(var(--border) / 0.7);
}

.rc-feature-body p {
  margin: 0;
}

.rc-feature-body code {
  font-size: 0.8125rem;
}

@media (prefers-reduced-motion: reduce) {
  .rc-feature,
  .rc-feature-mark,
  .rc-feature-title,
  .rc-feature-arrow {
    transition: none;
  }

  .rc-feature.is-link:hover .rc-feature-mark,
  .rc-feature.is-link:hover .rc-feature-arrow {
    transform: none;
  }
}
</style>
