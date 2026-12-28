import { useClipboard } from '@vueuse/core'

/**
 * Copies text to the clipboard and remembers which text was copied last, for a short while,
 * so a copy button can swap its icon to a check mark.
 *
 * `isCopied(text)` is true for `duration` milliseconds after `copy(text)` succeeds, and only
 * for that text, so several buttons can share one instance. When the Clipboard API is denied
 * (insecure context, permissions), the copy falls back to the legacy `execCommand` path, and
 * the text stays selectable either way.
 */
export function useCopyFeedback(duration = 1600) {
  const { copy, copied, text } = useClipboard({ copiedDuring: duration, legacy: true })

  return {
    copy,
    isCopied: (value: string) => copied.value && text.value === value,
  }
}
