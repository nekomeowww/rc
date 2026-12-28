import type MarkdownIt from 'markdown-it'

import { termsByComponent } from '../components/glossary/index.ts'

// A glossary tag name: `Rc`, `Kubernetes`, or `Tech`, then a capital letter or the end.
const tagName = String.raw`((?:Rc|Kubernetes|Tech)(?:[A-Z]\w*)?)\b`
const anyTag = new RegExp(`<${tagName}`, 'g')
const leadingTag = new RegExp(`^<${tagName}`)

/**
 * Warns at build time about a glossary tag that names no term, such as `<RcRepo />` for
 * `<RcRepository />`. Vue would otherwise render it as an unknown element with only a
 * runtime warning in the browser.
 *
 * A glossary tag is any tag whose name starts with `Rc`, `Kubernetes`, or `Tech` followed
 * by a capital letter or the end of the name (see `component` in
 * `components/glossary/types.ts`). Code spans and fences are not HTML tokens, so examples
 * in code are left alone.
 *
 * It also warns about a line that starts with a glossary tag followed by more text. NOTICE:
 * VitePress parses a line that starts with a component tag as HTML outside the paragraph,
 * even in the middle of one, so such a line ends the paragraph and its text follows bare. Keep the tag off the
 * start of the line.
 */
export function glossaryTags(md: MarkdownIt) {
  md.core.ruler.push('rc_glossary_tags', (state) => {
    const page = (state.env as { relativePath?: string } | undefined)?.relativePath ?? 'unknown page'
    const check = (html: string) => {
      for (const match of html.matchAll(anyTag)) {
        if (!termsByComponent.has(match[1]))
          console.warn(`[glossary] <${match[1]}> in ${page} names no glossary term. See .vitepress/components/glossary/terms/.`)
      }
    }
    state.tokens.forEach((token, index) => {
      if (token.type === 'html_block')
        check(token.content)
      // VitePress's form of a line that starts with a component tag: a top-level
      // `html_inline` token, then the rest of the line as a bare `inline` token.
      if (token.type === 'html_inline') {
        check(token.content)
        const leading = leadingTag.exec(token.content)
        const next = state.tokens[index + 1]
        if (leading && next?.type === 'inline' && next.content.trim())
          console.warn(`[glossary] A line in ${page} starts with <${leading[1]}>, which splits its paragraph. Move the tag off the start of the line.`)
      }
      for (const child of token.children ?? []) {
        if (child.type === 'html_inline')
          check(child.content)
      }
    })
  })
}
