import { describe, expect, it } from 'vitest'

import { focusOf } from './focus'

describe('focusOf', () => {
  it.each([
    ['guide/cli/worktree', 'worktree'],
    ['guide/cli/repo', 'repository'],
    ['reference/crds/workspaces/workspace-environment', 'environment'],
    ['reference/crds/workspaces/workspace-warm-pool', 'workspace'],
    ['guide/environments/examples/pytorch', 'environment'],
    ['guide/connect/index', 'gateway'],
    ['guide/deploy/features/gpu', 'feature'],
    ['reference/crds/devices/device', 'device'],
    ['changelog', 'none'],
  ])('lights %s as %s', (path, focus) => {
    expect(focusOf(path)).toBe(focus)
  })
})
