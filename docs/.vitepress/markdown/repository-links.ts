import type MarkdownIt from 'markdown-it'

import { existsSync, statSync } from 'node:fs'
import { dirname, relative, resolve, sep } from 'node:path'

export interface RepositoryLinksOptions {
  /** Absolute path of the VitePress `srcDir`. */
  srcDir: string
  /** Absolute path of the repository root. */
  repositoryRoot: string
  /** Base URL that repository-relative paths are appended to, such as `https://github.com/<org>/<repo>/blob/main`. */
  blobBaseURL: string
}

const schemePattern = /^[a-z][a-z\d+.-]*:/i

/**
 * Rewrites relative links of the published pages so they keep working on the site
 * and on GitHub from the same Markdown source:
 *
 * - A link that leaves `srcDir` (ADRs, design notes, Go sources, `config/`) points at
 *   the file on GitHub, because the site does not publish it.
 * - A link to a `README.md` inside `srcDir` points at the `index.md` that the
 *   `rewrites` config turns it into, because GitHub renders `README.md` as the
 *   folder page and VitePress resolves links against rewritten paths.
 */
export function repositoryLinks(md: MarkdownIt, options: RepositoryLinksOptions) {
  md.core.ruler.push('rc-repository-links', (state) => {
    const sourcePath: string | undefined = state.env.path
    if (!sourcePath)
      return

    for (const block of state.tokens) {
      for (const token of block.children ?? []) {
        if (token.type !== 'link_open')
          continue

        const href = token.attrGet('href')
        if (!href || href.startsWith('#') || href.startsWith('/') || schemePattern.test(href))
          continue

        const [path, fragment] = splitFragment(href)
        const target = resolve(dirname(sourcePath), decodeURI(path))
        const relativeToSrc = relative(options.srcDir, target)

        if (relativeToSrc.startsWith('..')) {
          const repositoryPath = relative(options.repositoryRoot, target).split(sep).join('/')
          const kind = existsSync(target) && statSync(target).isDirectory() ? 'tree' : 'blob'
          token.attrSet('href', `${options.blobBaseURL.replace('/blob/', `/${kind}/`)}/${repositoryPath}${fragment}`)
          token.attrSet('target', '_blank')
          token.attrSet('rel', 'noreferrer')
          continue
        }

        if (path === 'README.md' || path.endsWith('/README.md'))
          token.attrSet('href', `${path.slice(0, -'README.md'.length)}index.md${fragment}`)
      }
    }
  })
}

function splitFragment(href: string): [string, string] {
  const index = href.indexOf('#')

  return index === -1 ? [href, ''] : [href.slice(0, index), href.slice(index)]
}

