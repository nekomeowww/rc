import type { MaybeRefOrGetter } from 'vue'

import { useData } from 'vitepress'
import { computed, toValue } from 'vue'

import { isExternalLink, resolveLink } from '../components/shared/resolveLink'

/**
 * Returns a function that resolves `link` props against the current page, the way a Markdown
 * link resolves (see `resolveLink`). Use it for lists of links; `usePageLink` is the reactive
 * form for one link.
 *
 * The page is read when the function is called, so a template that calls it re-renders when
 * the reader moves to another page.
 */
export function useLinkResolver(): (link: string) => string {
  const { page } = useData()

  return link => resolveLink(link, page.value.relativePath)
}

/**
 * Resolves a component's `link` prop the way a Markdown link resolves: a relative Markdown
 * path against the current page, an absolute site path or a URL as is.
 *
 * `href` is undefined without a link. `isExternal` is true for a URL, so the caller can open
 * it in a new tab (`target="_blank"`, `rel="noreferrer"`).
 */
export function usePageLink(link: MaybeRefOrGetter<string | undefined>) {
  const resolve = useLinkResolver()

  const href = computed(() => {
    const value = toValue(link)
    return value ? resolve(value) : undefined
  })
  const isExternal = computed(() => {
    const value = toValue(link)
    return !!value && isExternalLink(value)
  })

  return { href, isExternal }
}
