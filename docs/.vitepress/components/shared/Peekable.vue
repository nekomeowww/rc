<script setup lang="ts">
/**
 * An inline link that shows a preview card on hover, in the colour of its `class`:
 *
 *   <Peekable href="/en/guide/concepts#repository" class="text-amber-700 dark:text-amber-300">
 *     <span class="i-mingcute-folder-git-line" /> Repository
 *     <template #peek>A named mirror of a Git remote …</template>
 *   </Peekable>
 *
 * In Markdown write `v-slot:peek`: the inline HTML parser does not accept `#peek` as an
 * attribute name and would leave the tag as text.
 *
 * The colour class sets only the text colour; the tint, the hover outline, and the focus
 * ring are mixed from `currentColor`, so any colour class works. The default slot stays
 * inline text, so it wraps and punctuates like a word; icons in it are centred on the text.
 *
 * At the `md` breakpoint and wider, hover or keyboard focus opens the `peek` slot in a card
 * that the pointer can move into (so links in it work), and a click follows `href`. Below
 * `md`, a tap opens the same slot in a bottom drawer instead. Without `href` it is a plain
 * span with the preview.
 */
import { TooltipArrow, TooltipContent, TooltipPortal, TooltipProvider, TooltipRoot, TooltipTrigger } from 'reka-ui'
import { DrawerContent, DrawerHandle, DrawerOverlay, DrawerPortal, DrawerRoot, DrawerTitle } from 'vaul-vue'
import { computed, ref, useSlots } from 'vue'

import { isExternalLink } from './resolveLink'
import { MEDIA_DESKTOP, useMediaQuery } from './useMediaQuery'

const props = defineProps<{
  /** Where a click goes. */
  href?: string
  /** The drawer title for screen readers. Defaults to the trigger text. */
  label?: string
}>()

const slots = useSlots()
const hasPeek = computed(() => !!slots.peek)
const external = computed(() => !!props.href && isExternalLink(props.href))

const isDesktop = useMediaQuery(MEDIA_DESKTOP)
const drawerOpen = ref(false)
// The drawer mounts on the first tap, so a page of links does not render a drawer each.
const drawerMounted = ref(false)
const trigger = ref<HTMLElement>()

/*
 * NOTICE: below `md` the trigger renders without `href`, as a button. VitePress's router
 * follows same-site links from a click listener on `window` in the capture phase, before the
 * trigger's own handler could cancel it. `isDesktop` is true on the server and until mount,
 * so the server markup (a link) hydrates as is and the switch happens after.
 */
const linkHref = computed(() => isDesktop.value || !hasPeek.value ? props.href : undefined)
const opensDrawer = computed(() => !isDesktop.value && hasPeek.value)

function openDrawer(event: Event) {
  if (!opensDrawer.value)
    return
  event.preventDefault()
  drawerMounted.value = true
  drawerOpen.value = true
}

function onKeydown(event: KeyboardEvent) {
  if (event.key === 'Enter' || event.key === ' ')
    openDrawer(event)
}

const drawerTitle = computed(() => props.label ?? trigger.value?.textContent?.trim() ?? '')
</script>

<template>
  <!-- `not-prose` keeps the theme's article link colour and underline off the link. -->
  <span class="rc-peek not-prose">
    <TooltipProvider :delay-duration="250" :skip-delay-duration="300">
      <TooltipRoot :disabled="!isDesktop || !hasPeek">
        <TooltipTrigger as-child>
          <component
            :is="linkHref ? 'a' : 'span'"
            ref="trigger"
            class="rc-peek-trigger"
            :href="linkHref"
            :target="linkHref && external ? '_blank' : undefined"
            :rel="linkHref && external ? 'noreferrer' : undefined"
            :role="opensDrawer ? 'button' : undefined"
            :aria-haspopup="opensDrawer ? 'dialog' : undefined"
            :tabindex="linkHref ? undefined : 0"
            @click="openDrawer"
            @keydown="onKeydown"
          >
            <slot />
          </component>
        </TooltipTrigger>
        <TooltipPortal>
          <TooltipContent class="rc-peek-card" side="top" :side-offset="8" :collision-padding="12">
            <slot name="peek" />
            <TooltipArrow class="rc-peek-arrow" :width="12" :height="6" />
          </TooltipContent>
        </TooltipPortal>
      </TooltipRoot>
    </TooltipProvider>

    <DrawerRoot v-if="drawerMounted && opensDrawer" v-model:open="drawerOpen" handle-only>
      <DrawerPortal>
        <DrawerOverlay class="rc-peek-overlay" />
        <DrawerContent class="rc-peek-drawer" :aria-describedby="undefined">
          <DrawerHandle class="rc-peek-handle" />
          <DrawerTitle class="sr-only">{{ drawerTitle }}</DrawerTitle>
          <slot name="peek" :close="() => (drawerOpen = false)" />
        </DrawerContent>
      </DrawerPortal>
    </DrawerRoot>
  </span>
</template>

<!--
  NOTICE: the card and the drawer are teleported to <body>, so these rules are global and
  prefixed `rc-peek`.
-->
<style>
.rc-peek {
  --rc-peek-tint: 10%;
  /*
   * NOTICE: inline, not inline-flex. Browsers allow a line break after an atomic inline box,
   * so an inline-flex link could leave a following comma or full stop alone on the next
   * line. Only the icons are inline-flex boxes (below).
   */
  display: inline;
  padding: 0.0625em 0.3em 0.0625em 0.25em;
  border-radius: 0.375em;
  background: color-mix(in srgb, currentColor var(--rc-peek-tint), transparent);
  font-weight: 500;
  line-height: 1.45;
  white-space: nowrap;
  /* See `--rc-outline-transition` in `theme/rc.css`: rest transparent at 0, hover at 2px. */
  outline: 2px solid transparent;
  outline-offset: 0;
  transition: background-color 0.15s ease, var(--rc-outline-transition);
}

.dark .rc-peek {
  --rc-peek-tint: 14%;
}

.rc-peek:hover,
.rc-peek:has(> .rc-peek-trigger[data-state$='open']) {
  --rc-peek-tint: 16%;
  outline-color: color-mix(in srgb, currentColor 45%, transparent);
  outline-offset: 2px;
}

.dark .rc-peek:hover,
.dark .rc-peek:has(> .rc-peek-trigger[data-state$='open']) {
  --rc-peek-tint: 24%;
}

.rc-peek:has(> .rc-peek-trigger:focus-visible) {
  outline-color: currentColor;
  outline-offset: 2px;
}

.rc-peek-trigger {
  display: inline;
  color: inherit;
  text-decoration: none;
  outline: none;
  cursor: pointer;
}

/*
 * Icons are inline-flex boxes centred on the text: `-0.125em` puts the middle of a 1em icon
 * on the middle of lowercase letters.
 */
.rc-peek-trigger > :is([class^='i-'], [class*=' i-'], svg, img, .rc-peek-icon) {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  margin-right: 0.25em;
  vertical-align: -0.125em;
}

/*
 * The preview card. A floating surface, so it is the one place with a shadow; it uses the
 * popover colours, so it is light on light pages and dark on dark ones.
 */
.rc-peek-card {
  z-index: 40;
  width: max-content;
  /* The space reka measures beside the trigger, so the card never runs past the viewport. */
  max-width: min(20rem, calc(100vw - 2rem), var(--reka-tooltip-content-available-width, 100vw));
  max-height: min(24rem, var(--reka-tooltip-content-available-height, 100vh));
  overflow-y: auto;
  overscroll-behavior: contain;
  overflow-wrap: anywhere;
  padding: 0.875rem 1rem;
  border-radius: 0.875rem;
  background: hsl(var(--popover, var(--background)));
  color: hsl(var(--popover-foreground, var(--foreground)));
  font-size: 0.8125rem;
  font-weight: 400;
  line-height: 1.55;
  white-space: normal;
  box-shadow:
    0 12px 32px -12px hsl(0 0% 0% / 0.25),
    0 0 0 1px hsl(var(--foreground) / 0.06);
  transform-origin: var(--reka-tooltip-content-transform-origin);
  animation: rc-peek-in 0.14s cubic-bezier(0.22, 1, 0.36, 1);
}

.dark .rc-peek-card {
  background: hsl(240 6% 12%);
  box-shadow:
    0 12px 32px -12px hsl(0 0% 0% / 0.7),
    0 0 0 1px hsl(0 0% 100% / 0.08);
}

.rc-peek-arrow {
  fill: hsl(var(--popover, var(--background)));
}

.dark .rc-peek-arrow {
  fill: hsl(240 6% 12%);
}

@keyframes rc-peek-in {
  from {
    opacity: 0;
    transform: scale(0.97);
  }
}

.rc-peek-overlay {
  position: fixed;
  inset: 0;
  z-index: 200;
  background: hsl(0 0% 0% / 0.4);
}

.rc-peek-drawer {
  position: fixed;
  right: 0;
  bottom: 0;
  left: 0;
  z-index: 201;
  display: flex;
  flex-direction: column;
  max-height: 85dvh;
  padding: 0.75rem 1.25rem max(1.25rem, env(safe-area-inset-bottom));
  border-radius: 1.5rem 1.5rem 0 0;
  background: hsl(var(--popover, var(--background)));
  color: hsl(var(--foreground));
  box-shadow: 0 -12px 36px -12px hsl(0 0% 0% / 0.35);
  font-size: 0.875rem;
  line-height: 1.6;
  outline: none;
}

.dark .rc-peek-drawer {
  background: hsl(240 6% 12%);
}

.rc-peek-drawer .rc-peek-handle {
  flex: none;
  margin-bottom: 1rem;
  background: hsl(var(--muted-foreground) / 0.35);
}

@media (prefers-reduced-motion: reduce) {
  .rc-peek {
    transition: none;
  }

  .rc-peek-card {
    animation: none;
  }

  .rc-peek-drawer,
  .rc-peek-overlay {
    animation: none !important;
    transition: none !important;
  }
}
</style>
