<script setup lang="ts">
import type { HTMLAttributes } from 'vue'

import { useEventListener, useTimeoutFn } from '@vueuse/core'
import { PopoverAnchor, PopoverArrow, PopoverContent, PopoverRoot } from 'reka-ui'
import { DrawerClose, DrawerTitle } from 'vaul-vue'
import { computed, onBeforeUnmount, ref, useId, watch } from 'vue'
import { useI18n } from 'vue-i18n'

import { useIsDesktop } from '../../composables/use-is-desktop'
import BottomDrawer from './BottomDrawer.vue'

/*
 * Shows details about one thing.
 *
 * By default it renders its own button. At the `md` breakpoint and wider, the details open
 * in a popover on the right of the button (on the left when the right has no room): after
 * a short delay on mouse hover, on keyboard focus, or on click and tap, which pins it open.
 * The popover renders next to its button rather than in a portal, so Tab moves from the
 * button into the popover and then on. Escape closes it and returns focus to the button.
 * Below `md`, a click or tap opens the same content in a bottom drawer.
 *
 * With `reference`, it renders no button: the caller anchors it to an element it already
 * has (such as a diagram node) and opens it with `v-model:open`.
 */
const props = withDefaults(defineProps<{
  /** Names the popover and the drawer for assistive technology, and heads the drawer. */
  title: string
  /** Accessible name of the close buttons. Defaults to the site's "Close". */
  closeLabel?: string
  /** Classes of the trigger button. */
  triggerClass?: HTMLAttributes['class']
  /** Opens the popover on mouse hover and keyboard focus, not only on click. */
  hover?: boolean
  /** CSS width of the desktop popover. */
  width?: string
  /** An element to anchor to instead of the built-in button. Open it with `v-model:open`. */
  reference?: HTMLElement | SVGElement | null
}>(), {
  closeLabel: undefined,
  triggerClass: undefined,
  hover: true,
  width: '22rem',
  reference: undefined,
})

defineSlots<{
  /** Content of the trigger button. Not used with `reference`. */
  trigger?: (props: { open: boolean }) => any
  /** Heading row of the popover and the drawer. Defaults to `title`. */
  header?: () => any
  /** The details. `close` closes the popover or drawer, for example after a link click. */
  default: (props: { close: () => void }) => any
}>()

const open = defineModel<boolean>('open', { default: false })

const { t } = useI18n()
const closeText = computed(() => props.closeLabel ?? t('rc.shared.close'))

const isDesktop = useIsDesktop()

// NOTICE: hover delays follow the transitions.dev intent-delay tokens: open after a short
// pause so a pointer passing over a grid does not flash popovers, close a little later so
// the pointer can travel from the button into the popover.
const OPEN_DELAY = 250
const CLOSE_DELAY = 200
// Pixels around the button and the popover that still count as inside. The two padded
// boxes overlap across the popover's side offset, which is the grace area between them.
const SAFE_PADDING = 12

// A pinned popover was opened by click, tap, Enter, or the caller, and ignores the pointer.
const pinned = ref(false)
const trigger = ref<HTMLButtonElement>()
const head = ref<HTMLElement>()
const contentId = useId()
const openDelay = ref(OPEN_DELAY)
const openTimer = useTimeoutFn(() => show(false), openDelay, { immediate: false })
const closeTimer = useTimeoutFn(() => {
  if (!pinned.value && !isPointerSafe())
    hide()
}, CLOSE_DELAY, { immediate: false })
// While an unpinned popover is open, document pointer moves decide when it closes.
const tracking = ref(false)
let suppressFocusOpen = false
let pointer: { x: number, y: number } | undefined

const triggerEl = computed(() => props.reference ?? trigger.value)
const popoverOpen = computed(() => open.value && isDesktop.value)
const drawerOpen = computed(() => open.value && !isDesktop.value)

const self: ActivePopover = {
  close: () => hide(),
  isPinned: () => pinned.value,
}

function clearTimers() {
  openTimer.stop()
  closeTimer.stop()
}

function show(pin: boolean) {
  clearTimers()
  pinned.value = pin
  open.value = true
  tracking.value = !pin
}

function hide() {
  clearTimers()
  tracking.value = false
  open.value = false
}

// Whoever opens it (this component or the caller), it becomes the one open popover.
watch(open, (value) => {
  if (value) {
    if (active && active !== self)
      active.close()
    active = self
    if (props.reference)
      pinned.value = true
  }
  else {
    pinned.value = false
    if (active === self)
      active = undefined
  }
}, { flush: 'sync' })

function isInside(rect: DOMRect | undefined, x: number, y: number) {
  return !!rect
    && x >= rect.left - SAFE_PADDING
    && x <= rect.right + SAFE_PADDING
    && y >= rect.top - SAFE_PADDING
    && y <= rect.bottom + SAFE_PADDING
}

/*
 * Hover closing reads the pointer position against the boxes of the button and the
 * popover, rather than pointerenter and pointerleave. Those events race when the popover
 * mounts, animates, or flips next to a stationary pointer, which made popovers flash.
 */
function isPointerSafe() {
  if (!pointer)
    return false
  const content = head.value?.closest('.rc-dp-pop')
  return isInside(triggerEl.value?.getBoundingClientRect(), pointer.x, pointer.y)
    || isInside(content?.getBoundingClientRect(), pointer.x, pointer.y)
}

function onDocumentPointerMove(event: PointerEvent) {
  if (event.pointerType !== 'mouse')
    return
  pointer = { x: event.clientX, y: event.clientY }
  if (isPointerSafe())
    closeTimer.stop()
  else if (!closeTimer.isPending.value)
    closeTimer.start()
}

// The getter reads `document` only while tracking, which only client event handlers start.
useEventListener(() => tracking.value ? document : undefined, 'pointermove', onDocumentPointerMove, { passive: true })

function onPointerEnter(event: PointerEvent) {
  if (!props.hover || !isDesktop.value || event.pointerType !== 'mouse' || open.value)
    return
  pointer = { x: event.clientX, y: event.clientY }
  openTimer.stop()
  // Moving from one open, unpinned popover to the next switches at once.
  const switching = active !== undefined && !active.isPinned()
  openDelay.value = switching ? 0 : OPEN_DELAY
  openTimer.start()
}

function onPointerLeave(event: PointerEvent) {
  // Before the popover opens, leaving cancels it; once open, pointer tracking decides.
  if (event.pointerType === 'mouse' && !open.value)
    openTimer.stop()
}

function onFocus(event: FocusEvent) {
  if (!props.hover || !isDesktop.value || suppressFocusOpen)
    return
  // Only keyboard focus opens; a mouse click focuses the button and is handled by onClick.
  if ((event.target as HTMLElement).matches(':focus-visible') && !open.value)
    show(false)
}

function onClick() {
  // A click on a hover-opened popover pins it; only a click on a pinned one closes it.
  if (open.value && (pinned.value || !isDesktop.value))
    hide()
  else
    show(true)
}

function onFocusOut(event: FocusEvent) {
  if (!isDesktop.value || props.reference)
    return
  const next = event.relatedTarget as Node | null
  const wrapper = event.currentTarget as HTMLElement
  if (next && !wrapper.contains(next) && open.value)
    hide()
}

function onOpenChange(value: boolean) {
  if (!value && open.value)
    hide()
}

// The anchor is not a reka-ui PopoverTrigger, so keep its own presses from counting as
// outside interactions that would close the popover before its click handler runs.
function onOutside(event: CustomEvent<{ originalEvent: Event }>) {
  const target = event.detail?.originalEvent?.target as Node | null | undefined
  if (target && triggerEl.value?.contains(target))
    event.preventDefault()
}

/*
 * The popover renders in place, not in a portal, so its Tab order follows its button. In
 * place, an ancestor with a `transform`, `filter`, or `contain` (such as a Concepts map
 * group during its entrance animation) becomes the containing block of its
 * `position: fixed`, and the popover lands far from its button and takes the ancestor's
 * fade. So the positioned wrapper is promoted to the top layer with the Popover API
 * (`popover="manual"`): the top layer ignores every ancestor's containing block, opacity,
 * clipping, and stacking, while the DOM order, and so Tab order, stays the same. reka-ui
 * keeps positioning it with floating-ui, which measures top-layer elements against the
 * viewport.
 * Reference: https://html.spec.whatwg.org/multipage/popover.html
 * Reference: `isTopLayer` in `@floating-ui/utils` 0.2.13 (`dist/floating-ui.utils.dom.mjs`),
 * which `@floating-ui/dom` 1.8.1 uses to measure top-layer elements against the viewport.
 */
watch(head, (el) => {
  const wrapper = el?.closest<HTMLElement>('[data-reka-popper-content-wrapper]')
  if (!wrapper || typeof wrapper.showPopover !== 'function' || wrapper.matches(':popover-open'))
    return
  wrapper.setAttribute('popover', 'manual')
  wrapper.showPopover()
  // Promotion changes the containing block after floating-ui measured; a resize event
  // makes its autoUpdate measure again.
  window.dispatchEvent(new Event('resize'))
}, { flush: 'post' })

function focusTrigger() {
  suppressFocusOpen = true
  triggerEl.value?.focus()
  suppressFocusOpen = false
}

onBeforeUnmount(hide)

const headClasses = ['flex', 'items-center', 'gap-2']
const titleClasses = [
  'flex',
  'flex-1',
  'items-center',
  'gap-2',
  'min-w-0',
  'm-0',
  'font-semibold',
  'leading-[1.35]',
  'text-[hsl(var(--foreground))]',
]
const closeClasses = [
  'inline-flex',
  'flex-none',
  'items-center',
  'justify-center',
  'w-7',
  'h-7',
  'rounded-lg',
  'text-[hsl(var(--muted-foreground))]',
  'cursor-pointer',
  'transition-[background-color,color]',
  'duration-150',
  'ease-[ease]',
  'hover:bg-[hsl(var(--muted))]',
  'hover:text-[hsl(var(--foreground))]',
  'focus-visible:[outline:2px_solid_hsl(var(--rc-accent))]',
  'focus-visible:outline-offset-1',
  'motion-reduce:transition-none',
]
</script>

<script lang="ts">
interface ActivePopover {
  close: () => void
  isPinned: () => boolean
}

// Only one detail popover is open at a time across the page. Only client event handlers
// touch this, so server rendering never shares it between requests.
let active: ActivePopover | undefined
</script>

<template>
  <div class="rc-dp contents" @focusout="onFocusOut">
    <PopoverRoot :open="popoverOpen" @update:open="onOpenChange">
      <PopoverAnchor v-if="reference" :reference="reference" />
      <PopoverAnchor v-else as-child>
        <button
          ref="trigger"
          type="button"
          :class="triggerClass"
          :data-state="open ? 'open' : 'closed'"
          aria-haspopup="dialog"
          :aria-expanded="open"
          :aria-controls="popoverOpen ? contentId : undefined"
          @pointerenter="onPointerEnter"
          @pointerleave="onPointerLeave"
          @focus="onFocus"
          @click="onClick"
        >
          <slot name="trigger" :open="open" />
        </button>
      </PopoverAnchor>

      <!--
        NOTICE: the popover is not portalled, so it inherits text styles from where it sits; a
        support matrix cell sets `white-space: nowrap`, which ran the text past the card. Reset
        them (`whitespace-normal`, `text-start`), and let long code words break so nothing
        overflows the card's width.
      -->
      <PopoverContent
        :id="contentId"
        :class="[
          'rc-dp-pop',
          'z-30',
          'max-h-[var(--reka-popover-content-available-height)]',
          'overflow-y-auto',
          'overscroll-contain',
          'whitespace-normal',
          '[overflow-wrap:anywhere]',
          'text-start',
          'pt-[0.875rem]',
          'px-4',
          'pb-4',
          'rounded-[0.875rem]',
          'bg-[hsl(var(--popover,var(--card)))]',
          'text-[hsl(var(--popover-foreground,var(--foreground)))]',
          '[box-shadow:0_0_0_1px_hsl(var(--foreground)/0.07),0_16px_36px_-14px_hsl(0_0%_0%/0.3),0_2px_6px_-2px_hsl(0_0%_0%/0.12)]',
          'text-[0.8125rem]',
          'leading-[1.6]',
          'origin-[var(--reka-popover-content-transform-origin)]',
          'data-[state=open]:animate-[rc-dp-in_0.16s_cubic-bezier(0.22,1,0.36,1)]',
          'data-[state=closed]:animate-[rc-dp-out_0.1s_ease-in]',
          'motion-reduce:animate-none!',
        ]"
        role="dialog"
        side="right"
        align="start"
        :side-offset="10"
        :arrow-padding="20"
        :collision-padding="16"
        :aria-label="title"
        :style="{ width: `min(${width}, calc(100vw - 2rem), var(--reka-popover-content-available-width, 100vw))` }"
        @open-auto-focus.prevent
        @close-auto-focus.prevent
        @escape-key-down="focusTrigger"
        @pointer-down-outside="onOutside"
        @focus-outside="onOutside"
      >
        <div ref="head" :class="[...headClasses, 'mb-2']">
          <div :class="[...titleClasses, 'text-[0.9375rem]']">
            <slot name="header">
              {{ title }}
            </slot>
          </div>
          <button type="button" :class="closeClasses" :aria-label="closeText" @click="hide(); focusTrigger()">
            <span class="i-lucide-x" aria-hidden="true" />
          </button>
        </div>
        <div class="rc-dp-body">
          <slot :close="hide" />
        </div>
        <!--
          The arrow continues the popover's 1px ring. Its path is only the two slanted sides; a
          2px stroke painted under the fill (`paint-order`) leaves 1px outside, as the ring
          does. The clip cuts the stroke's ends where they would poke into the popover past the
          arrow's base.
          NOTICE: `arrow-padding` keeps the arrow clear of the 0.875rem rounded corners, where
          the ring curves away from it. floating-ui measures the arrow before reka-ui rotates it
          for a side placement (7px long instead of 14px), so the padding is the corner radius
          plus 6px.
        -->
        <PopoverArrow
          :class="[
            'fill-[hsl(var(--popover,var(--card)))]',
            'stroke-[hsl(var(--foreground)/0.07)]',
            '[stroke-width:2px]',
            '[stroke-linejoin:miter]',
            '[paint-order:stroke]',
            'overflow-visible',
            '[clip-path:inset(0_-2px_-2px_-2px)]',
            '[&_path]:[vector-effect:non-scaling-stroke]',
          ]"
          :width="14"
          :height="7"
        />
      </PopoverContent>
    </PopoverRoot>

    <BottomDrawer
      v-if="!isDesktop"
      :open="drawerOpen"
      surface-class="bg-[hsl(var(--popover,var(--card)))]"
      @update:open="onOpenChange"
    >
      <div :class="[...headClasses, 'flex-none', 'mb-3']">
        <DrawerTitle :class="[...titleClasses, 'text-[1.0625rem]']">
          <slot name="header">
            {{ title }}
          </slot>
        </DrawerTitle>
        <DrawerClose :class="closeClasses" :aria-label="closeText">
          <span class="i-lucide-x" aria-hidden="true" />
        </DrawerClose>
      </div>
      <div :class="['rc-dp-body', 'overflow-y-auto', 'overscroll-contain']">
        <slot :close="hide" />
      </div>
    </BottomDrawer>
  </div>
</template>

<!--
  Kept as CSS: the Popover API reset of reka-ui's positioning wrapper, which this component
  does not render itself, the entrance keyframes, and the focus ring of links in the slot.
-->
<style>
/*
 * The positioned wrapper in the top layer (see the `watch(head)` above): clear the popover
 * defaults (centred with `inset: 0` and `margin: auto`, a border, padding, and a canvas
 * background), so only reka-ui's `left`, `top`, and `transform` place it.
 */
.rc-dp [data-reka-popper-content-wrapper][popover] {
  right: auto;
  bottom: auto;
  margin: 0;
  padding: 0;
  border: 0;
  background: transparent;
  color: inherit;
  overflow: visible;
}

@keyframes rc-dp-in {
  from {
    opacity: 0;
    transform: scale(0.97);
  }
}

@keyframes rc-dp-out {
  to {
    opacity: 0;
    transform: scale(0.98);
  }
}

.rc-dp-body a:focus-visible {
  border-radius: 0.25rem;
  outline: 2px solid hsl(var(--rc-accent));
  outline-offset: 2px;
}
</style>
