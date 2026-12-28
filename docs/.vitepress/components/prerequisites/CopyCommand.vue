<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

import { useCopyFeedback } from '../../composables/use-copy-feedback'
import { dedentCommand } from './dedent-command'

const props = defineProps<{
  /** The shell command. Several lines are kept as written, minus their common indentation. */
  command: string
}>()

const { t } = useI18n()
const { copy, isCopied } = useCopyFeedback()

const text = computed(() => dedentCommand(props.command))
const copied = computed(() => isCopied(text.value))
const label = computed(() => copied.value ? t('rc.shared.copied') : t('rc.prerequisites.copy-command'))
</script>

<template>
  <!--
    The colours of the site's code blocks: Catppuccin Latte and Mocha, the themes Shiki
    renders fenced code with (`--shiki-light`, `--shiki-light-bg`, and the dark pair on every
    `pre.shiki`).
  -->
  <div
    :class="[
      'flex',
      'items-start',
      'mt-2',
      'rounded-[0.625rem]',
      'bg-[#eff1f5]',
      'text-[#4c4f69]',
      'dark:bg-[#1e1e2e]',
      'dark:text-[#cdd6f4]',
    ]"
  >
    <pre
      :class="[
        'flex-1',
        'min-w-0',
        'm-0',
        'py-2.5',
        'pl-3.5',
        'pr-2',
        'overflow-x-auto',
        'bg-transparent',
        '[font-family:DM_Mono,ui-monospace,SFMono-Regular,Menlo,Monaco,Consolas,monospace]',
        'text-[0.8125rem]',
        'leading-[1.65]',
        'whitespace-pre',
      ]"
    ><code :class="['p-0', 'border-0', 'bg-none', 'text-inherit', '[font:inherit]']">{{ text }}</code></pre>
    <!-- Beside the command, not over it, so a long line scrolls inside `pre` and ends before the button. -->
    <button
      type="button"
      :class="[
        'inline-flex',
        'flex-none',
        'my-[0.3125rem]',
        'mr-[0.3125rem]',
        'ml-0',
        'items-center',
        'justify-center',
        'w-[1.875rem]',
        'h-[1.875rem]',
        'rounded-lg',
        'text-[0.9375rem]',
        'cursor-pointer',
        '[transition:background-color_0.2s_ease,color_0.2s_ease]',
        'motion-reduce:transition-none',
        'hover:bg-[hsl(var(--rc-accent)/0.12)]',
        'focus-visible:bg-[hsl(var(--rc-accent)/0.12)]',
        'hover:text-[hsl(var(--rc-accent-text))]',
        'focus-visible:text-[hsl(var(--rc-accent-text))]',
        copied ? 'text-[hsl(var(--rc-accent-text))]' : 'text-muted-foreground',
      ]"
      :title="label"
      :aria-label="label"
      @click="copy(text)"
    >
      <span :class="copied ? 'i-lucide-check' : 'i-lucide-copy'" aria-hidden="true" />
    </button>
  </div>
</template>
