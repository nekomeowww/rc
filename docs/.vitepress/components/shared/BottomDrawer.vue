<script setup lang="ts">
import type { HTMLAttributes } from 'vue'

import { DrawerContent, DrawerHandle, DrawerOverlay, DrawerPortal, DrawerRoot } from 'vaul-vue'

/**
 * The bottom drawer that `DetailPopover` and `Peekable` open below the `md` breakpoint: a
 * dimmed overlay and a sheet with a drag handle, teleported to `<body>`. The default slot is
 * the sheet's content after the handle; it should hold a vaul-vue `DrawerTitle`.
 */
defineProps<{
  /** Classes of the sheet surface, such as its background. */
  surfaceClass?: HTMLAttributes['class']
}>()

const open = defineModel<boolean>('open', { default: false })

// The resting drawer motion is vaul-vue's; reduced motion turns it off. NOTICE: vaul-vue
// injects its `[data-vaul-*]` rules at run time, after the site CSS, so a utility that
// competes with one of them (the handle background) needs `!`.
const reduceMotion = ['motion-reduce:animate-none!', 'motion-reduce:transition-none!']
</script>

<template>
  <DrawerRoot v-model:open="open" handle-only>
    <DrawerPortal>
      <DrawerOverlay :class="['fixed', 'inset-0', 'z-200', 'bg-[hsl(0_0%_0%/0.4)]', ...reduceMotion]" />
      <DrawerContent
        :class="[
          'fixed',
          'right-0',
          'bottom-0',
          'left-0',
          'z-201',
          'flex',
          'flex-col',
          'max-h-[85dvh]',
          'pt-3',
          'px-5',
          'pb-[max(1.25rem,env(safe-area-inset-bottom))]',
          'rounded-t-[1.5rem]',
          'text-[hsl(var(--foreground))]',
          '[box-shadow:0_-12px_36px_-12px_hsl(0_0%_0%/0.35)]',
          'text-[0.875rem]',
          'leading-[1.6]',
          '[outline:none]',
          ...reduceMotion,
          surfaceClass,
        ]"
        :aria-describedby="undefined"
      >
        <DrawerHandle :class="['flex-none', 'mb-4', 'bg-[hsl(var(--muted-foreground)/0.35)]!']" />
        <slot />
      </DrawerContent>
    </DrawerPortal>
  </DrawerRoot>
</template>
