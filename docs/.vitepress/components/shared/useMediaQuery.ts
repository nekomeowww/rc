import type { Ref } from 'vue'

import { onBeforeUnmount, onMounted, ref } from 'vue'

/**
 * Tracks a CSS media query. On the server, and until the component mounts, the value is
 * `initial`, so server and client render the same markup during hydration.
 *
 * NOTICE: `@vueuse/core` (`useMediaQuery`, `useBreakpoints`) does not resolve from the docs
 * package, because pnpm only links it under the theme. This is the small part we need.
 */
export function useMediaQuery(query: string, initial = true): Ref<boolean> {
  const matches = ref(initial)
  let media: MediaQueryList | undefined

  function update() {
    matches.value = media?.matches ?? initial
  }

  onMounted(() => {
    media = window.matchMedia(query)
    update()
    media.addEventListener('change', update)
  })

  onBeforeUnmount(() => {
    media?.removeEventListener('change', update)
  })

  return matches
}

/** Tailwind's `md` breakpoint, where the docs switch from drawers to popovers. */
export const MEDIA_DESKTOP = '(min-width: 768px)'
