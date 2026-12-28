import type { Router } from 'vitepress'

// How long to wait for the target to render, and to keep it in place while content above it
// settles. Both end early when the reader scrolls.
const FIND_TIMEOUT = 2000
const SETTLE_TIMEOUT = 2500

const READER_EVENTS = ['wheel', 'touchstart', 'pointerdown', 'keydown'] as const

let cancelPrevious: (() => void) | undefined

/**
 * Scrolls to the `#hash` target of the current URL once it exists, and keeps it at the top
 * while the content above it changes height, until the reader scrolls or a few seconds pass.
 *
 * WORKAROUND: a link to a heading on another page could land at the top of that page.
 * Root cause: VitePress 2.0.0-alpha.21 looks the target up one tick after the route changes
 * (`scrollTo` in `vitepress/dist/client/app/router.js`). On some pages the new page has not
 * rendered by then, so `getElementById` returns null and the router never scrolls. The
 * theme's sidebar also calls `scrollIntoView({ block: 'center' })` on the active sidebar item
 * (`DocSidebarItem.vue`), which scrolls the window too. Content that renders in the browser,
 * such as Mermaid diagrams, then grows above the target and pushes it down.
 * Reference: Get Started > Concepts, reached from a term on a page under Environments > Examples.
 * Remove when: the router finds a target that renders late, the sidebar scrolls only its own
 * container, and the diagrams reserve their height before they render.
 */
export function scrollToHashTarget() {
  cancelPrevious?.()
  const id = decodeURIComponent(location.hash.slice(1))
  if (!id)
    return

  let frame = 0
  let observer: ResizeObserver | undefined
  let settleTimer: ReturnType<typeof setTimeout> | undefined
  const started = performance.now()

  const stop = () => {
    cancelAnimationFrame(frame)
    observer?.disconnect()
    clearTimeout(settleTimer)
    for (const type of READER_EVENTS)
      window.removeEventListener(type, stop)
    cancelPrevious = undefined
  }
  cancelPrevious = stop
  for (const type of READER_EVENTS)
    window.addEventListener(type, stop, { passive: true })

  const find = () => {
    const target = document.getElementById(id)
    if (!target) {
      if (performance.now() - started < FIND_TIMEOUT)
        frame = requestAnimationFrame(find)
      else
        stop()
      return
    }
    // `scroll-padding-top` on the root keeps the target clear of the sticky header (rc.css).
    const align = () => target.scrollIntoView({ block: 'start' })
    align()
    observer = new ResizeObserver(align)
    observer.observe(document.body)
    settleTimer = setTimeout(stop, SETTLE_TIMEOUT)
  }
  frame = requestAnimationFrame(find)
}

/** Runs `scrollToHashTarget` after each client-side navigation and after the first load. */
export function installHashScroll(router: Router) {
  if (typeof window === 'undefined')
    return
  const previous = router.onAfterRouteChange
  router.onAfterRouteChange = async (href) => {
    await previous?.(href)
    scrollToHashTarget()
  }
  window.addEventListener('load', scrollToHashTarget, { once: true })
}
