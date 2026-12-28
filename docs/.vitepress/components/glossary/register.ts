import type { App } from 'vue'

import { defineComponent, h } from 'vue'

import { glossary } from '.'
import Term from './Term.vue'

/**
 * Registers every glossary term as a global component named by its `component` field, so a
 * page writes `<RcRepository />`, `<KubernetesPVC />`, or `<RcWorktree>Worktrees</RcWorktree>`.
 * Each one renders `<Term>` for its term and passes `plain` and the default slot through.
 * `markdown/glossary.ts` warns at build time about a tag that names no term.
 */
export function registerGlossary(app: App) {
  app.component('Term', Term)
  for (const term of glossary) {
    app.component(term.component, defineComponent({
      name: term.component,
      props: {
        /** Renders no link, only the preview. */
        plain: Boolean,
      },
      setup(props, { slots }) {
        return () => h(Term, { name: term.id, plain: props.plain }, slots)
      },
    }))
  }
}
