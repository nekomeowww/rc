/** One entry of a `<FileTree>`: a directory when it has `children`, a file otherwise. */
export interface TreeNode {
  /** The file or directory name, such as `cmd/` or `Makefile`. */
  name: string
  /** A one-line role, shown after the name. */
  desc?: string
  /** Child entries. A node with children renders as an expandable directory. */
  children?: TreeNode[]
  /** Starts the directory expanded. */
  open?: boolean
}

/** One step of a `<DevLoop>`. */
export interface LoopStep {
  /** An UnoCSS icon class, such as `i-lucide-git-branch`. */
  icon: string
  title: string
  /** A command shown in monospace under the title. */
  command?: string
  /** One short sentence. */
  desc?: string
}

/** Locale strings of `<PhaseTableDemo>`. Every field defaults to `locales/<locale>/developer.yaml`. */
export interface PhaseDemoLabels {
  phase: string
  observation: string
  act: string
  condition: string
  healthy: string
  unhealthy: string
  runs: string
  blocked: string
  noAct: string
  needs: string
  notCounted: string
  ready: string
  reset: string
  caption: string
}
