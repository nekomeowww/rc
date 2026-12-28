import type { ComputedRef } from 'vue'

import { useMediaQuery } from '@vueuse/core'

/** Tailwind's `md` breakpoint, where the docs switch from drawers to popovers. */
export const MEDIA_DESKTOP = '(min-width: 768px)'

/**
 * Whether the viewport is at the `md` breakpoint or wider (`MEDIA_DESKTOP`). On the server,
 * and until the component mounts, it is `true`, so server and client render the same
 * (desktop) markup during hydration and switch after.
 */
export function useIsDesktop(): ComputedRef<boolean> {
  // Any width at or past the breakpoint makes the server value `true`.
  return useMediaQuery(MEDIA_DESKTOP, { ssrWidth: 768 })
}
