<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

import CopyCommand from './CopyCommand.vue'

// A checklist of what must be ready before a task. Each child is a `<Prerequisite>`:
//
//   <Prerequisites check="rcctl doctor">
//   <Prerequisite title="rc is installed" command="kubectl get crd workspaces.workspaces.rc.ayaka.io">
//
//   The CRDs come with the Helm chart. See [Installation](deploy/installation.md).
//
//   </Prerequisite>
//   </Prerequisites>
const props = defineProps<{
  /**
   * An optional command that checks every item at once, shown under the list with a copy
   * button. Write several lines as one attribute without blank lines.
   */
  check?: string
  /** The label above `check`. Defaults to "Check everything" in the page's language. */
  checkTitle?: string
}>()

const { t } = useI18n()

const checkLabel = computed(() => props.checkTitle ?? t('rc.prerequisites.check-all'))
</script>

<template>
  <!-- No border: a soft surface like `Card.vue`. -->
  <div
    :class="[
      'not-prose',
      'mt-5',
      'mb-7',
      'p-[1.125rem]',
      '[@media(max-width:640px)]:p-3.5',
      'rounded-[0.875rem]',
      'bg-secondary/85',
      'dark:bg-secondary/55',
    ]"
  >
    <!--
      NOTICE: `!` on the margin because the article's list rule in `theme/rc.css` outranks a
      utility; the box padding alone sets the inset.
    -->
    <ul :class="['flex', 'flex-col', 'gap-3.5', 'm-0!', 'p-0', 'list-none']">
      <slot />
    </ul>
    <div v-if="check" :class="['mt-4', 'pt-3.5', 'border-t', 'border-[hsl(var(--border)/0.7)]']">
      <div
        :class="[
          'flex',
          'items-center',
          'gap-2',
          'font-semibold',
          'text-[0.875rem]',
          'leading-[1.375rem]',
          'text-foreground',
        ]"
      >
        <span :class="['i-lucide-square-terminal', 'text-[1rem]', 'text-[hsl(var(--rc-accent-text))]']" aria-hidden="true" />
        {{ checkLabel }}
      </div>
      <CopyCommand :command="check" />
    </div>
  </div>
</template>
