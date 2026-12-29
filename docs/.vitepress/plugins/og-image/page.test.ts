import { describe, expect, it } from 'vitest'

import { describePage, trailOf } from './page'

describe('describePage', () => {
  it('reads the first paragraph after the heading', () => {
    expect(describePage('# Quick start\n\nGo from zero\nin a few minutes.\n\nMore text.\n', 'en')).toBe('Go from zero in a few minutes.')
  })

  it('skips frontmatter, anchors, and admonitions before the paragraph', () => {
    const markdown = '---\ntitle: X\n---\n\n# X {#x}\n\n<a id="top"></a>\n\n> [!NOTE]\n> A note.\n\nThe body.\n'
    expect(describePage(markdown, 'en')).toBe('The body.')
  })

  it('turns glossary tags into term names of the locale', () => {
    expect(describePage('# Q\n\nGo to a working <RcWorkspace /> with <Rcctl />.\n', 'en')).toBe('Go to a working Workspace with rcctl.')
  })

  it('keeps the text a glossary tag wraps', () => {
    expect(describePage('# Q\n\nMirror <RcRepository>repositories</RcRepository> once.\n', 'en')).toBe('Mirror repositories once.')
  })

  it('keeps a paragraph that starts with a glossary tag', () => {
    expect(describePage('# Q\n\n<RcWorktree /> clones are cheap.\n', 'en')).toBe('Worktree clones are cheap.')
  })

  it('drops links, code marks, and emphasis but keeps their text', () => {
    expect(describePage('# Q\n\nSee [the guide](./guide.md), run `rcctl doctor`, and **read** *this*.\n', 'en'))
      .toBe('See the guide, run rcctl doctor, and read this.')
  })

  // ROOT CAUSE:
  //
  // A page that starts with a `<script setup>` block, such as the concepts page, gave its
  // imports as the description: the opening tag line was skipped like any component line,
  // and the code lines after it read as the first paragraph.
  //
  // Script and style blocks are now removed before the paragraph is looked for.
  it('skips a script setup block and a style block before the heading', () => {
    const markdown = '<script setup lang="ts">\nimport type { Labels } from \'./types\'\n\nconst labels = { total: \'x\' }\n</script>\n\n<style scoped>\n.map { color: red }\n</style>\n\n# Concepts\n\nThe body.\n'
    expect(describePage(markdown, 'en')).toBe('The body.')
  })

  it('returns an empty string when a fence or table comes first', () => {
    expect(describePage('# Q\n\n```sh\nrcctl\n```\n', 'en')).toBe('')
    expect(describePage('# Q\n\n| a | b |\n', 'en')).toBe('')
  })
})

describe('trailOf', () => {
  const folders = {
    'guide': 'Guide',
    'guide/cli': 'CLI',
  }

  it('lists the labels of the folders a page sits in', () => {
    expect(trailOf('guide/cli/worktree', folders)).toEqual(['Guide', 'CLI'])
  })

  it('leaves out folders without a label', () => {
    expect(trailOf('guide/unknown/page', folders)).toEqual(['Guide'])
  })

  it('is empty for a page at the locale root', () => {
    expect(trailOf('changelog', folders)).toEqual([])
  })
})
