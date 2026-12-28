/*
 * The support marks every docs component uses, so a check, a cross, and a caution look the
 * same on the runtime matrix, the isolation levels, the platform cards, and the support
 * matrix. The icons are the convention set for the site:
 *
 * - `yes`: supported or covered, a green `i-mingcute-check-circle-fill`.
 * - `no`: not supported or not covered, a red `i-mingcute-close-circle-fill`.
 * - `partial`: supported with a condition, or a cost, an amber `i-mingcute-warning-fill`.
 * - `unknown`: a claim rc does not make, a muted `i-mingcute-question-fill`.
 *
 * `MarkIcon.vue` holds the class names.
 */

export type Mark = 'yes' | 'no' | 'partial' | 'unknown'

/** One line of a mark list: a mark and its text. Words in backticks render as code. */
export interface MarkItem {
  mark: Mark
  text: string
}

/** Splits text on backticks so that odd segments render as `<code>`. */
export function segments(text: string) {
  return text.split('`').map((part, index) => ({ part, code: index % 2 === 1 }))
}
