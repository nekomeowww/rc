<script setup lang="ts">
/**
 * An inline link that shows a preview card on hover, in the colour of its `class`:
 *
 *   <Peekable href="/en/guide/get-started/concepts#repository" class="text-amber-700 dark:text-amber-300">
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
import { DrawerTitle } from 'vaul-vue'
import { computed, ref, useSlots } from 'vue'

import { useIsDesktop } from '../../composables/use-is-desktop'
import BottomDrawer from './BottomDrawer.vue'
import { isExternalLink } from './resolveLink'

const props = defineProps<{
  /** Where a click goes. */
  href?: string
  /** The drawer title for screen readers. Defaults to the trigger text. */
  label?: string
}>()

const slots = useSlots()
const hasPeek = computed(() => !!slots.peek)
const external = computed(() => !!props.href && isExternalLink(props.href))

const isDesktop = useIsDesktop()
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

// The card and the drawer share a surface: the popover colour, and a fixed dark grey on dark
// pages.
const cardSurface = ['bg-[hsl(var(--popover,var(--background)))]', 'dark:bg-[hsl(240_6%_12%)]']

const drawerTitle = computed(() => props.label ?? trigger.value?.textContent?.trim() ?? '')
</script>

<template>
  <!--
    `not-prose` keeps the theme's article link colour and underline off the link.
    NOTICE: `inline`, not `inline-flex`. Browsers allow a line break after an atomic inline
    box, so an inline-flex link could leave a following comma or full stop alone on the next
    line. Only the icons are inline-flex boxes (see the style block).
    The outline rests transparent at offset 0 and moves to 2px on hover; see
    `--rc-outline-transition` in `theme/rc.css`.
  -->
  <span
    :class="[
      'rc-peek',
      'not-prose',
      'inline',
      'pt-[0.0625em]',
      'pr-[0.3em]',
      'pb-[0.0625em]',
      'pl-[0.25em]',
      'rounded-[0.375em]',
      '[--rc-peek-tint:10%]',
      'dark:[--rc-peek-tint:14%]',
      'bg-[color-mix(in_srgb,currentColor_var(--rc-peek-tint),transparent)]',
      'font-medium',
      'leading-[1.45]',
      'whitespace-nowrap',
      '[outline:2px_solid_transparent]',
      'outline-offset-0',
      '[transition:background-color_0.15s_ease,var(--rc-outline-transition)]',
      'motion-reduce:transition-none',
    ]"
  >
    <TooltipProvider :delay-duration="250" :skip-delay-duration="300">
      <TooltipRoot :disabled="!isDesktop || !hasPeek">
        <TooltipTrigger as-child>
          <component
            :is="linkHref ? 'a' : 'span'"
            ref="trigger"
            :class="['rc-peek-trigger', 'inline', 'text-inherit', 'no-underline', '[outline:none]', 'cursor-pointer']"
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
          <!--
            The preview card. A floating surface, so it is the one place with a shadow; it uses
            the popover colours, so it is light on light pages and dark on dark ones. Its max
            sizes are the space reka measures beside the trigger, so the card never runs past
            the viewport.
          -->
          <TooltipContent
            :class="[
              'z-40',
              'w-max',
              'max-w-[min(20rem,calc(100vw-2rem),var(--reka-tooltip-content-available-width,100vw))]',
              'max-h-[min(24rem,var(--reka-tooltip-content-available-height,100vh))]',
              'overflow-y-auto',
              'overscroll-contain',
              '[overflow-wrap:anywhere]',
              'py-[0.875rem]',
              'px-4',
              'rounded-[0.875rem]',
              ...cardSurface,
              'text-[hsl(var(--popover-foreground,var(--foreground)))]',
              'text-[0.8125rem]',
              'font-normal',
              'leading-[1.55]',
              'whitespace-normal',
              '[box-shadow:0_12px_32px_-12px_hsl(0_0%_0%/0.25),0_0_0_1px_hsl(var(--foreground)/0.06)]',
              'dark:[box-shadow:0_12px_32px_-12px_hsl(0_0%_0%/0.7),0_0_0_1px_hsl(0_0%_100%/0.08)]',
              'origin-[var(--reka-tooltip-content-transform-origin)]',
              'animate-[rc-peek-in_0.14s_cubic-bezier(0.22,1,0.36,1)]',
              'motion-reduce:animate-none',
            ]"
            side="top"
            :side-offset="8"
            :collision-padding="12"
          >
            <slot name="peek" />
            <TooltipArrow :class="['fill-[hsl(var(--popover,var(--background)))]', 'dark:fill-[hsl(240_6%_12%)]']" :width="12" :height="6" />
          </TooltipContent>
        </TooltipPortal>
      </TooltipRoot>
    </TooltipProvider>

    <BottomDrawer v-if="drawerMounted && opensDrawer" v-model:open="drawerOpen" :surface-class="cardSurface">
      <DrawerTitle class="sr-only">{{ drawerTitle }}</DrawerTitle>
      <slot name="peek" :close="() => (drawerOpen = false)" />
    </BottomDrawer>
  </span>
</template>

<!--
  Kept as CSS: the hover, open, and focus states of the chip, whose order (focus over open
  over hover) rests on the specificity of their `:has()` selectors; the icons, which come
  from the slot; and the card's keyframes.
-->
<style>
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

@keyframes rc-peek-in {
  from {
    opacity: 0;
    transform: scale(0.97);
  }
}
</style>
