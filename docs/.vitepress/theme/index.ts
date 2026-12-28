import { createTheme } from '@proj-airi/vitepress-theme'

import Card from '../components/Card.vue'
import Cards from '../components/Cards.vue'
import Home from '../components/Home.vue'
import Peekable from '../components/shared/Peekable.vue'
import { registerGlossary } from '../components/glossary/register'
import Mermaid from '../components/Mermaid.vue'
import Prerequisite from '../components/prerequisites/Prerequisite.vue'
import Prerequisites from '../components/prerequisites/Prerequisites.vue'
import { installHashScroll } from './hash-scroll'

import '../components/glossary/tones.css'
import './rc.css'

export default createTheme({
  home: Home,
  messages: {
    en: {
      docs: {
        theme: {
          home: {
            subtitle: 'Persistent, Kubernetes-native development workspaces and agent sandboxes.',
          },
        },
      },
    },
  },
  enhanceApp({ app, router }) {
    // Lands links to a heading on another page on that heading (see `hash-scroll.ts`).
    installHashScroll(router)
    // LXGW 975 Yuan for the Chinese text. The module adds font faces with the FontFace API,
    // which exists only in the browser.
    if (!import.meta.env.SSR)
      import('virtual:cjk-font')
    // Used by ```mermaid fences, see `markdown/mermaid.ts`.
    app.component('Mermaid', Mermaid)
    // Link cards for section index pages: <Cards><Card icon title link>…</Card></Cards>.
    app.component('Cards', Cards)
    app.component('Card', Card)
    // Checklists for task pages: <Prerequisites check><Prerequisite title command>…</Prerequisite></Prerequisites>.
    app.component('Prerequisites', Prerequisites)
    app.component('Prerequisite', Prerequisite)
    // Glossary terms in prose: <RcRepository />, <KubernetesPVC />, <RcWorktree>Worktrees</RcWorktree>.
    registerGlossary(app)
    // Inline links with a preview card: <Peekable href class="text-amber-700 …">…<template #peek>…</template></Peekable>.
    app.component('Peekable', Peekable)
  },
})
