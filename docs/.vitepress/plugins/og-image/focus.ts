import type { EntityKind } from '../../components/home/factory/layout.ts'

/** The landing scene kinds an OG card can light; `none` is the whole floor, nothing lit. */
export type SceneFocus = 'none' | Extract<EntityKind, 'repository' | 'worktree' | 'environment' | 'workspace' | 'agent' | 'device' | 'feature' | 'gateway'>

export const sceneFocuses: readonly SceneFocus[] = [
  'none',
  'repository',
  'worktree',
  'environment',
  'workspace',
  'agent',
  'device',
  'feature',
  'gateway',
]

/**
 * Page path prefixes (under the locale folder, without `.md`) and the kind each lights.
 * The first match wins, so a more specific prefix comes before a shorter one.
 */
const focusByPrefix: [prefix: string, focus: SceneFocus][] = [
  ['guide/cli/repo', 'repository'],
  ['reference/crds/repositories/repository', 'repository'],
  ['guide/cli/worktree', 'worktree'],
  ['reference/crds/repositories/worktree', 'worktree'],
  ['guide/environments/', 'environment'],
  ['guide/cli/env', 'environment'],
  ['reference/envspec', 'environment'],
  ['reference/crds/workspaces/workspace-environment', 'environment'],
  ['reference/crds/workspaces/actor', 'agent'],
  ['reference/crds/configs/agent-credential', 'agent'],
  ['guide/cli/devices', 'device'],
  ['guide/deploy/targets/devices', 'device'],
  ['reference/crds/devices/', 'device'],
  ['guide/deploy/features/', 'feature'],
  ['guide/connect/', 'gateway'],
  ['guide/operate/security/sandbox-gateway', 'gateway'],
  ['guide/cli/workspace', 'workspace'],
  ['guide/cli/run-and-exec', 'workspace'],
  ['guide/cli/ps', 'workspace'],
  ['guide/deploy/runtimes/', 'workspace'],
  ['guide/operate/warm-pools', 'workspace'],
  ['reference/crds/workspaces/workspace', 'workspace'],
]

/** A page path under its locale folder, without `.md`: `guide/cli/worktree`, or `guide/cli/index` for a folder page. */
export function focusOf(path: string): SceneFocus {
  return focusByPrefix.find(([prefix]) => path.startsWith(prefix))?.[1] ?? 'none'
}
