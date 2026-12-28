/** A link shown in a concept's popover. */
export interface ConceptLink {
  text: string
  /** A relative Markdown path (`environments/README.md`, `../reference/crds/repositories/worktree.md#spec`) or `#anchor`. */
  link: string
}

/** One term on the concept map. */
export interface ConceptTerm {
  name: string
  /** An UnoCSS icon class, such as `i-lucide-git-branch`. */
  icon: string
  /** Two or three short sentences on how it works. */
  summary: string
  /** Section on the current page, such as `#worktree`. */
  anchor: string
  /** Generated reference page of the kind, when the term is a Kubernetes kind. */
  reference?: string
  /** Guide pages that explain the mechanism. */
  guides?: ConceptLink[]
}

/** A group of related terms, matching a section of the page. */
export interface ConceptGroup {
  id: string
  title: string
  icon: string
  /** Section on the current page, such as `#workspaces`. */
  anchor: string
  /** Marks a group whose terms are proposed designs. */
  proposed?: boolean
  terms: ConceptTerm[]
}

/** Words the map shows around the data. `{count}` and `{groups}` are replaced. */
export interface ConceptMapLabels {
  /** For example `{count} terms in {groups} groups`. */
  total: string
  /** Accessible name of a group's term count, for example `{count} terms`. */
  count: string
  onPage: string
  reference: string
  proposed: string
  /** Accessible name of the close buttons. */
  close: string
  /** Short hint shown under the total, for example `Hover, focus, or tap a term`. */
  hint: string
}

export function formatLabel(template: string, values: Record<string, number>): string {
  return template.replace(/\{(\w+)\}/g, (match, key: string) => key in values ? String(values[key]) : match)
}
