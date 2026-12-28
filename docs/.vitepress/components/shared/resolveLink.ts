import { withBase } from 'vitepress'

const schemePattern = /^[a-z][a-z\d+.-]*:/i

/** Reports whether a link leaves the site (it has a URL scheme). */
export function isExternalLink(link: string): boolean {
  return schemePattern.test(link)
}

/**
 * Turns a Markdown file link from a component prop into the clean URL of the published
 * page. VitePress does this for Markdown links, but not for component props.
 *
 * A relative path (`features.md`, `../use-cases/README.md`, `deploy/gpu.md#dra`) resolves
 * against `relativePath`, the current page's source path from `useData().page`; an absolute
 * site path, a `#hash`, or a URL is used as is.
 */
export function resolveLink(link: string, relativePath: string): string {
  if (isExternalLink(link) || link.startsWith('#'))
    return link
  if (link.startsWith('/'))
    return withBase(link)

  const [path = '', hash] = link.split('#', 2)
  const segments = relativePath.split('/').slice(0, -1)
  for (const segment of path.split('/')) {
    if (segment === '..')
      segments.pop()
    else if (segment !== '.' && segment !== '')
      segments.push(segment)
  }

  // Folder pages are `README.md` in the sources and `index.md` after `rewrites`.
  let url = `/${segments.join('/')}`.replace(/(?:README|index)\.md$/, '').replace(/\.md$/, '')
  if (path.endsWith('/') && !url.endsWith('/'))
    url += '/'

  return withBase(hash ? `${url}#${hash}` : url)
}
