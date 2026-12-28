import type MarkdownIt from 'markdown-it'

/**
 * Renders ```` ```mermaid ```` fences as the client-only `<Mermaid>` component
 * (`.vitepress/components/Mermaid.vue`), which draws the diagram in the browser.
 *
 * The diagram source goes into the `code` prop percent-encoded, so nothing in it reaches
 * the Vue template compiler as markup or as a `{{ }}` interpolation: `encodeURIComponent`
 * leaves only `A-Z a-z 0-9 - _ . ! ~ * ' ( )` unescaped, and none of them can end a
 * double-quoted attribute.
 *
 * A fence can name node details that the page attaches with `provideMermaidDetails`
 * (`components/shared/mermaidDetails.ts`): ```` ```mermaid details=components ````. The
 * name may hold only letters, digits, `-`, and `_`.
 */
export function mermaidFences(md: MarkdownIt) {
  const fence = md.renderer.rules.fence

  md.renderer.rules.fence = (tokens, index, options, env, self) => {
    const token = tokens[index]
    const [lang, ...params] = token.info.trim().split(/\s+/)
    if (lang !== 'mermaid')
      return fence ? fence(tokens, index, options, env, self) : self.renderToken(tokens, index, options)

    const details = params.map(param => /^details=([\w-]+)$/.exec(param)?.[1]).find(Boolean)
    const detailsAttr = details ? ` details="${details}"` : ''
    return `<Mermaid code="${encodeURIComponent(token.content)}"${detailsAttr} />\n`
  }
}
