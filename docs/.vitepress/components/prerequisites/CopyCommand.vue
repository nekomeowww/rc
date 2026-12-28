<script setup lang="ts">
import { useData } from 'vitepress'
import { computed, ref } from 'vue'

const props = defineProps<{
  /** The shell command. Several lines are kept as written, minus their common indentation. */
  command: string
}>()

const { lang } = useData()

/*
 * Authors may indent the continuation lines of a multi-line attribute to line up with the
 * Markdown around it; that indentation is not part of the command.
 */
const text = computed(() => {
  const lines = props.command.replace(/^\n+|\s+$/g, '').split('\n')
  const indents = lines.slice(1)
    .filter(line => line.trim() !== '')
    .map(line => line.match(/^[ \t]*/)?.[0].length ?? 0)
  const common = indents.length ? Math.min(...indents) : 0

  return [lines[0] ?? '', ...lines.slice(1).map(line => line.slice(common))].join('\n')
})

const isZh = computed(() => lang.value.startsWith('zh'))
const copied = ref(false)
let timer: ReturnType<typeof setTimeout> | undefined

async function copy() {
  try {
    await navigator.clipboard.writeText(text.value)
    copied.value = true
    clearTimeout(timer)
    timer = setTimeout(() => {
      copied.value = false
    }, 1600)
  }
  catch {
    // Clipboard access can be denied (insecure context, permissions); the text stays selectable.
  }
}
</script>

<template>
  <div class="rc-copy-command">
    <pre><code>{{ text }}</code></pre>
    <button
      type="button"
      class="rc-copy-command-button"
      :class="{ 'is-copied': copied }"
      :title="copied ? (isZh ? '已复制' : 'Copied') : (isZh ? '复制命令' : 'Copy command')"
      :aria-label="copied ? (isZh ? '已复制' : 'Copied') : (isZh ? '复制命令' : 'Copy command')"
      @click="copy"
    >
      <span v-if="copied" class="i-lucide-check" aria-hidden="true" />
      <span v-else class="i-lucide-copy" aria-hidden="true" />
    </button>
  </div>
</template>

<style scoped>
/*
 * The colours of the site's code blocks: Catppuccin Latte and Mocha, the themes Shiki
 * renders fenced code with (`--shiki-light`, `--shiki-light-bg`, and the dark pair on every
 * `pre.shiki`).
 */
.rc-copy-command {
  display: flex;
  align-items: flex-start;
  margin-top: 0.5rem;
  border-radius: 0.625rem;
  background: #eff1f5;
  color: #4c4f69;
}

.rc-copy-command pre {
  flex: 1;
  min-width: 0;
  margin: 0;
  padding: 0.625rem 0.5rem 0.625rem 0.875rem;
  overflow-x: auto;
  background: transparent;
  font-family: 'DM Mono', ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
  font-size: 0.8125rem;
  line-height: 1.65;
  white-space: pre;
}

.rc-copy-command code {
  padding: 0;
  border: 0;
  background: none;
  color: inherit;
  font: inherit;
}

.rc-copy-command-button {
  /* Beside the command, not over it, so a long line scrolls inside `pre` and ends before the button. */
  display: inline-flex;
  flex: none;
  margin: 0.3125rem 0.3125rem 0.3125rem 0;
  align-items: center;
  justify-content: center;
  width: 1.875rem;
  height: 1.875rem;
  border-radius: 0.5rem;
  color: hsl(var(--muted-foreground));
  font-size: 0.9375rem;
  cursor: pointer;
  transition: background-color 0.2s ease, color 0.2s ease;
}

.rc-copy-command-button:hover,
.rc-copy-command-button:focus-visible {
  background-color: hsl(var(--rc-accent) / 0.12);
  color: hsl(var(--rc-accent-text));
}

.rc-copy-command-button.is-copied {
  color: hsl(var(--rc-accent-text));
}

@media (prefers-reduced-motion: reduce) {
  .rc-copy-command-button {
    transition: none;
  }
}
</style>

<style>
/* Unscoped: dark mode is a class on `<html>`, outside this component. */
html.dark .rc-copy-command {
  background: #1e1e2e;
  color: #cdd6f4;
}
</style>
