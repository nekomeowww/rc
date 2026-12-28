import type MarkdownIt from 'markdown-it'

/**
 * Wraps every Markdown table in `<div class="rc-table">`. The wrapper is the rounded frame
 * and scrolls sideways on a narrow screen, so the table itself can stay `display: table`
 * with `width: 100%` and fill the frame. A table that scrolls by itself has to be
 * `display: block`, which leaves its rows as wide as their content, short of the frame.
 */
export function tableFrames(md: MarkdownIt) {
  md.renderer.rules.table_open = (tokens, index, options, _env, self) =>
    `<div class="rc-table">${self.renderToken(tokens, index, options)}`
  md.renderer.rules.table_close = (tokens, index, options, _env, self) =>
    `${self.renderToken(tokens, index, options)}</div>\n`
}
