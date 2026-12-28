/*
 * Types of the docs glossary (`./index.ts`): every rc term, Kubernetes term, and third-party
 * technology that a term component (`<RcRepository />`), `<Term name>`, or a Mermaid node
 * can name.
 *
 * NOTICE: the glossary modules hold data only and import nothing but each other, because
 * three different loaders read them: the Vue components in the browser,
 * `markdown/glossary.ts` inside the VitePress config (Node, outside Vite, so no YAML or
 * `import.meta.glob`), and `uno.config.ts`, which reads the term files as text and
 * safelists every icon class they name. Write every icon class as a literal string so that
 * scan finds it.
 */

export type Locale = 'en' | 'zh-Hans'

/** A value in each docs locale. */
export interface Localized<T> {
  'en': T
  'zh-Hans': T
}

/** What a term names: an rc concept, a standard Kubernetes term, or a third-party technology. */
export type TermKind = 'rc' | 'kubernetes' | 'tech'

/** The family of an rc term. Each family has one tone (see `familyTones`). */
export type TermFamily
  = | 'code'
    | 'storage'
    | 'workspace'
    | 'environment'
    | 'execution'
    | 'credentials'
    | 'devices'
    | 'runtime'
    | 'components'

/**
 * The colour of a term: a `.rc-tone-<tone>` class of `./tones.css` (see `./tones.ts`). The first nine are the Mermaid node classes of `Mermaid.vue`, with
 * the same hues, so a chip and a diagram node of the same term look alike:
 *
 *   repo       amber    Repository and the other code terms
 *   worktree   emerald  Worktree
 *   workspace  violet   Workspace terms, rc-kube
 *   env        cyan     Environment terms, enva
 *   storage    blue     storage terms
 *   gateway    rose     datad and its Sandbox Gateway
 *   client     fuchsia  rcctl
 *   device     lime     Device terms
 *
 * The rest have no Mermaid class yet:
 *
 *   exec        red      execution terms (WorkspaceExec, Actor, ...)
 *   credential  pink     Credential terms
 *   runtime     indigo   RuntimeDefinition and runtime planning terms
 *   component   teal     rc programs and libraries
 *   kubernetes  blue     standard Kubernetes terms (the `storage` hue, as PVC nodes use it)
 *   tech        neutral  third-party technologies; the logo shows its colours on hover
 */
export type TermTone
  = | 'repo'
    | 'worktree'
    | 'workspace'
    | 'env'
    | 'storage'
    | 'gateway'
    | 'client'
    | 'device'
    | 'exec'
    | 'credential'
    | 'runtime'
    | 'component'
    | 'kubernetes'
    | 'tech'

/** The tone of each rc family. A term may override it (`tone`) to match its diagram node. */
export const familyTones: Record<TermFamily, TermTone> = {
  code: 'repo',
  storage: 'storage',
  workspace: 'workspace',
  environment: 'env',
  execution: 'exec',
  credentials: 'credential',
  devices: 'device',
  runtime: 'runtime',
  components: 'component',
}

/**
 * A link target. A string is either a URL, or a Markdown source path relative to the locale
 * root (`guide/get-started/concepts.md#worktree`, `reference/crds/repositories/worktree.md`), which exists in every
 * locale and is resolved for the current one by `resolveTermLink`. A localized value gives
 * a different target per locale, for example an upstream page with a translation.
 */
export type TermLink = string | Localized<string>

export interface TermLinks {
  /** Where the term is explained: the Concepts page section, or an upstream concept page. */
  concept?: TermLink
  /** The guide page that shows how to use it. */
  guide?: TermLink
  /** The reference: the CRD page of a kind, a CLI reference, or the project's home page. */
  reference?: TermLink
}

export interface GlossaryTerm {
  /** Stable id, kebab case. `<Term name>` accepts it as well as any name or alias. */
  id: string
  /**
   * The global component that writes this term in Markdown, PascalCase with the kind as a
   * prefix: `Rc` for rc terms, `Kubernetes` for Kubernetes terms, `Tech` for technologies
   * (`<RcRepository />`, `<KubernetesPVC />`, `<TechPyTorch />`). Written out, not derived,
   * so a tag in a page can be searched for and found here.
   */
  component: string
  kind: TermKind
  /** Family of an rc term. */
  family?: TermFamily
  /** Overrides the family tone, where a Mermaid node class already colours the term. */
  tone?: TermTone
  /** The form a chip shows by default. */
  name: Localized<string>
  /** Other names and plural forms that `<Term name>` and diagram labels match. */
  aliases?: Localized<string[]>
  /** An UnoCSS icon class: `i-mingcute-*` for rc terms, `i-devicon-*` for the others. */
  icon: string
  /**
   * A runtime logo from `components/logos/RuntimeLogo.vue`, for technologies that no
   * installed icon set has. Shown instead of `icon` in a chip.
   */
  logo?: 'runc' | 'gvisor' | 'kata-containers' | 'sysbox'
  /** One line: what it is. */
  summary: Localized<string>
  links: TermLinks
  /**
   * A general technology that the docs only mention, such as a language: it renders as its
   * logo and plain text, with no tint, link, or preview card.
   */
  iconOnly?: boolean
  /** A design without an API in the code yet (see TERMS_AND_CONCEPTS.md). */
  proposed?: boolean
}
