import type { TermTone } from './types'

/**
 * The `.rc-tone-<tone>` class of `./tones.css`, which sets `--rc-tone` and `--rc-tone-text`
 * on an element. A chip pairs it with `text-[var(--rc-tone-text)]` to take the tone's text
 * colour; `<Peekable>` mixes its tint, hover outline, and focus ring from `currentColor`, so
 * the text colour is all a tone has to set there.
 *
 * The hues live in one place, `./tones.css`, which the Concepts map and the component cards
 * read too, so a term has one colour in prose, on a chip, and on a card. Light pages use the
 * Tailwind 700 shade, which keeps at least 4.5:1 contrast on white and on its own 10% tint;
 * dark pages use the 300 shade, about 8:1 or more on the near-black page. The hues are the
 * Mermaid node classes of `Mermaid.vue` (see `TermTone`). Execution terms are red rather
 * than orange, so they stay apart from the amber code terms.
 *
 * Kubernetes blue is the logo's #326ce5, darkened to #2557c4 for 6.5:1 on white and
 * lightened to #9bbcf7 on dark pages.
 * Source: https://github.com/kubernetes/kubernetes/blob/v1.33.0/logo/logo.svg (fill #326ce5)
 * Reference: https://github.com/kubernetes/kubernetes/blob/v1.33.0/logo/colors.md
 *
 * Technologies are not coloured: neutral text, and a grey logo that shows its own colours
 * on hover (see `Term.vue`).
 *
 * NOTICE: the class is plain CSS from `./tones.css`, not a UnoCSS utility, so building its
 * name from the tone is safe.
 */
export function toneVarsClass(tone: TermTone): string {
  return `rc-tone-${tone}`
}
