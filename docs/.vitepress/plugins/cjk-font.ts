// After the injeca Docs, adapted for a VitePress site whose Chinese text lives in Markdown pages.
// Source: https://github.com/moeru-ai/injeca/blob/a361694ff67b4f2b2feb4b4cf0bf585e0f328a68/apps/docs/scripts/cjk-font.ts

import type { Plugin } from 'vite'

import { createHash } from 'node:crypto'
import { mkdirSync, readdirSync, readFileSync, writeFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'

import subsetFont from 'subset-font'

const ID = 'virtual:cjk-font'

/** The family name that `uno.config.ts` puts after the Latin fonts of every stack. */
export const CJK_FONT_FAMILY = 'LXGW 975 Yuan SC'

const WEIGHTS = [400, 700] as const

const docsRoot = fileURLToPath(new URL('../..', import.meta.url))
const cache = join(docsRoot, 'node_modules/.cache/cjk-font')
const require = createRequire(import.meta.url)
const font = (weight: number) => require.resolve(`@proj-airi/font-lxgw-975yuan/files/LXGW975YuanSC-${weight}W.ttf`)

/**
 * Every file whose text the site shows: the pages, the components and the sidebar labels in
 * `.vitepress/`, and the theme's own Chinese strings (search, outline, and footer labels).
 */
function textFiles(): string[] {
  const themeLocales = join(dirname(require.resolve('@proj-airi/vitepress-theme/package.json')), 'src/locales')
  const roots = [
    { dir: join(docsRoot, 'content'), pattern: /\.md$/ },
    { dir: join(docsRoot, '.vitepress'), pattern: /\.(?:ts|vue)$/ },
    { dir: themeLocales, pattern: /\.(?:ts|json|ya?ml)$/ },
  ]
  const skipped = new Set(['cache', 'dist', 'node_modules', 'public'])

  const files: string[] = []
  const walk = (dir: string, pattern: RegExp) => {
    for (const entry of readdirSync(dir, { withFileTypes: true })) {
      const path = join(dir, entry.name)
      if (entry.isDirectory()) {
        if (!skipped.has(entry.name))
          walk(path, pattern)
      }
      else if (pattern.test(entry.name)) {
        files.push(path)
      }
    }
  }
  for (const { dir, pattern } of roots)
    walk(dir, pattern)

  return files
}

/**
 * LXGW 975 Yuan for the Chinese text of the site, cut down to the characters the sources use.
 * Each weight of the full font is about 15 MB; the cut is some hundred KB. Latin text keeps
 * Allo and DM Mono, which come first in the font stacks, so only CJK characters reach this font.
 *
 * The module adds the faces with the FontFace API, so it only runs in the browser. The browser
 * downloads a face only when a page shows one of its characters.
 */
export function cjkFont(): Plugin {
  return {
    name: 'rc-docs:cjk-font',
    resolveId: id => (id === ID ? `\0${ID}` : undefined),
    async load(id) {
      if (id !== `\0${ID}`)
        return

      const files = textFiles()
      for (const file of files)
        this.addWatchFile(file)

      // The characters outside of Latin and its punctuation: CJK, kana, and full-width forms.
      const text = [...new Set([...files.map(file => readFileSync(file, 'utf8')).join('')].filter(char => char.codePointAt(0)! >= 0x2E80))].sort().join('')

      mkdirSync(cache, { recursive: true })
      const imports: string[] = []
      for (const weight of WEIGHTS) {
        const hash = createHash('sha256').update(`${weight}:${text}`).digest('hex').slice(0, 10)
        const path = join(cache, `975-${weight}-${hash}.woff2`)
        try {
          readFileSync(path)
        }
        catch {
          writeFileSync(path, await subsetFont(readFileSync(font(weight)), text, { targetFormat: 'woff2' }))
        }
        imports.push(`import w${weight} from ${JSON.stringify(`${path}?url`)}`)
      }

      return `${imports.join('\n')}
for (const [url, weight] of [${WEIGHTS.map(weight => `[w${weight}, '${weight}']`).join(', ')}])
  document.fonts.add(new FontFace(${JSON.stringify(CJK_FONT_FAMILY)}, \`url(\${url}) format('woff2')\`, { weight, display: 'swap' }))
`
    },
  }
}
