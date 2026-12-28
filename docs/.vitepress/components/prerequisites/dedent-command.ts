/**
 * Trims a shell command written as a component attribute: drops the leading blank lines and
 * the trailing whitespace, and removes the indentation that the continuation lines share.
 *
 * Authors may indent the continuation lines of a multi-line attribute to line up with the
 * Markdown around it; that indentation is not part of the command. The first line keeps its
 * text as written, and blank lines do not count toward the shared indentation.
 */
export function dedentCommand(command: string): string {
  const [first = '', ...rest] = command.replace(/^\n+|\s+$/g, '').split('\n')
  const indents = rest
    .filter(line => line.trim() !== '')
    .map(line => line.match(/^[ \t]*/)?.[0].length ?? 0)
  const common = indents.length ? Math.min(...indents) : 0

  return [first, ...rest.map(line => line.slice(common))].join('\n')
}
