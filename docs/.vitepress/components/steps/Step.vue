<script setup lang="ts">
defineProps<{
  title: string
  /** An optional UnoCSS icon class shown before the title, such as `i-lucide-rocket`. */
  icon?: string
}>()
</script>

<template>
  <!--
    The counter lives on the list in `Steps.vue`.
    NOTICE: `!` on the margin because the article's `li + li` rule in `theme/rc.css` outranks a utility.
  -->
  <li
    :class="[
      'group/step',
      'relative',
      'flex',
      'gap-4',
      'm-0!',
      'px-0',
      'pt-0',
      'pb-3.5',
      'last:pb-0',
      '[counter-increment:rc-step]',
      // The line from this badge to the top of the next one.
      'not-last:before:content-empty',
      'not-last:before:absolute',
      'not-last:before:top-[3.125rem]',
      'not-last:before:bottom-[-0.375rem]',
      'not-last:before:left-[calc(1rem-1px)]',
      'not-last:before:w-[2px]',
      'not-last:before:rounded-[1px]',
      'not-last:before:bg-[linear-gradient(hsl(var(--rc-accent)/0.45),hsl(var(--border)))]',
    ]"
  >
    <span
      :class="[
        'inline-flex',
        'flex-none',
        'items-center',
        'justify-center',
        'w-8',
        'h-8',
        'rounded-full',
        'bg-[hsl(var(--rc-accent)/0.12)]',
        'text-[hsl(var(--rc-accent-text))]',
        'text-[0.875rem]',
        'font-bold',
        'tabular-nums',
        // Puts the badge's centre on the title's centre inside the step's surface.
        'mt-2.5',
        '[transition:background-color_0.2s_ease,color_0.2s_ease]',
        'motion-reduce:transition-none',
        'before:content-[counter(rc-step)]',
        'group-hover/step:bg-[hsl(var(--rc-accent))]',
        'group-hover/step:text-[hsl(var(--rc-accent-foreground))]',
      ]"
      aria-hidden="true"
    />
    <!-- No border: a soft surface like `Card.vue`, a little deeper on hover. -->
    <div
      :class="[
        'flex-1',
        'min-w-0',
        'pt-3.5',
        'px-[1.125rem]',
        'pb-4',
        'rounded-[0.875rem]',
        'bg-secondary/85',
        'dark:bg-secondary/55',
        '[transition:background-color_0.2s_ease]',
        'motion-reduce:transition-none',
        'group-hover/step:bg-[hsl(var(--rc-accent)/0.08)]',
      ]"
    >
      <div
        :class="[
          'flex',
          'items-center',
          'gap-2',
          'mb-1.5',
          'font-semibold',
          'text-[1.0625rem]',
          'leading-6',
          'text-foreground',
        ]"
      >
        <span v-if="icon" :class="[icon, 'text-[1rem]', 'text-[hsl(var(--rc-accent-text))]']" aria-hidden="true" />
        {{ title }}
      </div>
      <div :class="['rc-step-body', 'text-[0.9375rem]', 'leading-[1.7]', 'text-foreground/80']">
        <slot />
      </div>
    </div>
  </li>
</template>

<style>
/*
 * Rules for the rendered Markdown in the slot. NOTICE: kept as unscoped CSS on purpose: the
 * article rules in `theme/rc.css` (`.docs-article .rc-table`, the list margins) tie with
 * these selectors, and this block loads after `rc.css` and wins the tie, while a utility
 * loads before it and loses.
 */
.rc-step-body > :first-child {
  margin-top: 0;
}

.rc-step-body > :last-child {
  margin-bottom: 0;
}

.rc-step-body p {
  margin: 0.375rem 0;
}

.rc-step-body ul {
  margin: 0.375rem 0;
  padding-left: 1.125rem;
  list-style: disc;
}

.rc-step-body li + li {
  margin-top: 0.125rem;
}

.rc-step-body a {
  color: hsl(var(--foreground));
  font-weight: 500;
  text-decoration: underline;
  text-decoration-color: hsl(var(--rc-accent) / 0.4);
  text-underline-offset: 3px;
  transition: color 0.2s ease, text-decoration-color 0.2s ease;
}

.rc-step-body a:hover {
  color: hsl(var(--rc-accent-text));
  text-decoration-color: currentColor;
}

@media (prefers-reduced-motion: reduce) {
  .rc-step-body a {
    transition: none;
  }
}
</style>
