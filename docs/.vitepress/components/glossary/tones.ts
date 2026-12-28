import type { TermTone } from './types'

/**
 * The colour of each tone, as classes for `<Peekable>`. A tone sets only the text colour;
 * `<Peekable>` mixes its tint, hover outline, and focus ring from `currentColor`, so any
 * colour class works there.
 *
 * The hues live in one place, `./tones.css` (`.rc-tone-<tone>`), which the Concepts map and
 * the component cards read too, so a term has one colour in prose, on a chip, and on a card.
 * Light pages use the Tailwind 700 shade, which keeps at least 4.5:1 contrast on white and
 * on its own 10% tint; dark pages use the 300 shade, about 8:1 or more on the near-black
 * page. The hues are the Mermaid node classes of `Mermaid.vue` (see `TermTone`). Execution
 * terms are red rather than orange, so they stay apart from the amber code terms.
 *
 * NOTICE: `uno.config.ts` reads this file as text and safelists every class in it, because
 * the classes reach the page only through a bound `class`. Keep them literal strings.
 */
export const toneClasses: Record<TermTone, string> = {
  repo: 'rc-tone-repo text-[var(--rc-tone-text)]',
  worktree: 'rc-tone-worktree text-[var(--rc-tone-text)]',
  workspace: 'rc-tone-workspace text-[var(--rc-tone-text)]',
  env: 'rc-tone-env text-[var(--rc-tone-text)]',
  storage: 'rc-tone-storage text-[var(--rc-tone-text)]',
  gateway: 'rc-tone-gateway text-[var(--rc-tone-text)]',
  client: 'rc-tone-client text-[var(--rc-tone-text)]',
  device: 'rc-tone-device text-[var(--rc-tone-text)]',
  exec: 'rc-tone-exec text-[var(--rc-tone-text)]',
  credential: 'rc-tone-credential text-[var(--rc-tone-text)]',
  runtime: 'rc-tone-runtime text-[var(--rc-tone-text)]',
  component: 'rc-tone-component text-[var(--rc-tone-text)]',
  // Kubernetes blue: the logo's #326ce5, darkened to #2557c4 for 6.5:1 on white and lightened
  // to #9bbcf7 on dark pages (`./tones.css`).
  // Source: https://github.com/kubernetes/kubernetes/blob/v1.33.0/logo/logo.svg (fill #326ce5)
  // Reference: https://github.com/kubernetes/kubernetes/blob/v1.33.0/logo/colors.md
  kubernetes: 'rc-tone-kubernetes text-[var(--rc-tone-text)]',
  // Technologies are not coloured: neutral text, and a grey logo that shows its own colours
  // on hover (see `Term.vue`).
  tech: 'rc-tone-tech text-[var(--rc-tone-text)]',
}

/** The `.rc-tone-<tone>` class of `./tones.css`, which sets `--rc-tone` and `--rc-tone-text`. */
export function toneVarsClass(tone: TermTone): string {
  return `rc-tone-${tone}`
}
