import { describe, expect, it } from 'vitest'

import { findTerm, glossary, normalizeTermName, primaryTermLink, termTone } from '.'

describe('glossary', () => {
  it('gives every term a unique id and component', () => {
    expect(new Set(glossary.map(term => term.id)).size).toBe(glossary.length)
    expect(new Set(glossary.map(term => term.component)).size).toBe(glossary.length)
  })

  it('prefixes every component with its kind', () => {
    const prefixes = { rc: 'Rc', kubernetes: 'Kubernetes', tech: 'Tech' } as const
    for (const term of glossary)
      expect(term.component.startsWith(prefixes[term.kind]), term.id).toBe(true)
  })
})

describe('normalizeTermName', () => {
  it('ignores case, quotes, and spacing', () => {
    expect(normalizeTermName('  `Workspace`   Mount ')).toBe('workspace mount')
  })
})

describe('findTerm', () => {
  it('finds a term by id, component, name, or alias in any locale', () => {
    const worktree = findTerm('worktree')
    expect(worktree?.component).toBe('RcWorktree')
    expect(findTerm('RcWorktree')).toBe(worktree)
    expect(findTerm('Worktrees')).toBe(worktree)
    expect(findTerm('子 PVC')).toBe(worktree)
  })

  it('returns undefined for an unknown name', () => {
    expect(findTerm('no such term')).toBeUndefined()
  })
})

describe('termTone', () => {
  it('uses the family tone of an rc term', () => {
    expect(termTone(findTerm('Repository')!)).toBe('repo')
  })

  it('prefers the tone a term sets over its family', () => {
    expect(termTone(findTerm('Worktree')!)).toBe('worktree')
  })

  it('uses the kind tone of Kubernetes and technology terms', () => {
    expect(termTone(findTerm('PVC')!)).toBe('kubernetes')
    expect(termTone(findTerm('Docker')!)).toBe('tech')
  })
})

describe('primaryTermLink', () => {
  it('prefers a page on the site over an upstream page', () => {
    expect(primaryTermLink(findTerm('Docker')!)).toBe('guide/deploy/features/docker.md')
  })

  it('falls back to the first upstream link', () => {
    const pod = findTerm('Pod')!
    expect(primaryTermLink(pod)).toEqual(pod.links.concept)
  })
})
