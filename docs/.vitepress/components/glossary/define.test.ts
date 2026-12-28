import { describe, expect, it } from 'vitest'

import { defineTerms } from './define'

describe('defineTerms', () => {
  it('sets the kind and family of the group on every entry', () => {
    const [term] = defineTerms({ kind: 'rc', family: 'code' }, [
      { id: 'repository', component: 'RcRepository', name: 'Repository', icon: 'i-mingcute-folder-git-line', summary: { 'en': 'A', 'zh-Hans': 'B' }, links: {} },
    ])
    expect(term.kind).toBe('rc')
    expect(term.family).toBe('code')
  })

  it('leaves the family out when the group has none', () => {
    const [term] = defineTerms({ kind: 'tech' }, [
      { id: 'go', component: 'TechGo', name: 'Go', icon: 'i-devicon-go', summary: { 'en': 'A', 'zh-Hans': 'B' }, links: {} },
    ])
    expect(term).not.toHaveProperty('family')
  })

  it('uses a string name in every locale', () => {
    const [term] = defineTerms({ kind: 'tech' }, [
      { id: 'go', component: 'TechGo', name: 'Go', icon: 'i-devicon-go', summary: { 'en': 'A', 'zh-Hans': 'B' }, links: {} },
    ])
    expect(term.name).toEqual({ 'en': 'Go', 'zh-Hans': 'Go' })
  })

  it('keeps a localized name as written', () => {
    const name = { 'en': 'Storage archive', 'zh-Hans': '存储归档' }
    const [term] = defineTerms({ kind: 'rc', family: 'storage' }, [
      { id: 'storage-archive', component: 'RcStorageArchive', name, icon: 'i-mingcute-archive-line', summary: { 'en': 'A', 'zh-Hans': 'B' }, links: {} },
    ])
    expect(term.name).toEqual(name)
  })

  it('gives the locales without aliases an empty list', () => {
    const [term] = defineTerms({ kind: 'tech' }, [
      { id: 'go', component: 'TechGo', name: 'Go', aliases: { en: ['Golang'] }, icon: 'i-devicon-go', summary: { 'en': 'A', 'zh-Hans': 'B' }, links: {} },
    ])
    expect(term.aliases).toEqual({ 'en': ['Golang'], 'zh-Hans': [] })
  })

  it('leaves aliases out when the entry has none', () => {
    const [term] = defineTerms({ kind: 'tech' }, [
      { id: 'go', component: 'TechGo', name: 'Go', icon: 'i-devicon-go', summary: { 'en': 'A', 'zh-Hans': 'B' }, links: {} },
    ])
    expect(term).not.toHaveProperty('aliases')
  })

  it('falls back to the icon of the group', () => {
    const [term] = defineTerms({ kind: 'kubernetes', icon: 'i-devicon-kubernetes' }, [
      { id: 'pod', component: 'KubernetesPod', name: 'Pod', summary: { 'en': 'A', 'zh-Hans': 'B' }, links: {} },
    ])
    expect(term.icon).toBe('i-devicon-kubernetes')
  })

  it('throws on an entry without an icon', () => {
    expect(() => defineTerms({ kind: 'tech' }, [
      { id: 'go', component: 'TechGo', name: 'Go', summary: { 'en': 'A', 'zh-Hans': 'B' }, links: {} },
    ])).toThrow('"go" has no icon')
  })
})
