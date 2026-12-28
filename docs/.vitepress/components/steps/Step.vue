<script setup lang="ts">
defineProps<{
  title: string
  /** An optional UnoCSS icon class shown before the title, such as `i-lucide-rocket`. */
  icon?: string
}>()
</script>

<template>
  <li class="rc-step">
    <span class="rc-step-marker" aria-hidden="true" />
    <div class="rc-step-content">
      <div class="rc-step-title">
        <span v-if="icon" class="rc-step-icon" :class="icon" aria-hidden="true" />
        {{ title }}
      </div>
      <div class="rc-step-body">
        <slot />
      </div>
    </div>
  </li>
</template>

<style>
/* Unscoped: the counter lives on `.rc-steps` in `Steps.vue`. */
.rc-step {
  position: relative;
  display: flex;
  gap: 1rem;
  margin: 0;
  padding: 0 0 0.875rem;
  counter-increment: rc-step;
}

.rc-step:last-child {
  padding-bottom: 0;
}

/* The line from this badge to the next one. */
.rc-step:not(:last-child)::before {
  content: '';
  position: absolute;
  /* From under this badge to the top of the next one. */
  top: 3.125rem;
  bottom: -0.375rem;
  left: calc(1rem - 1px);
  width: 2px;
  border-radius: 1px;
  background: linear-gradient(hsl(var(--rc-accent) / 0.45), hsl(var(--border)));
}

.rc-step-marker {
  display: inline-flex;
  flex: none;
  align-items: center;
  justify-content: center;
  width: 2rem;
  height: 2rem;
  border-radius: 999px;
  background: hsl(var(--rc-accent) / 0.12);
  color: hsl(var(--rc-accent-text));
  font-size: 0.875rem;
  font-weight: 700;
  font-variant-numeric: tabular-nums;
  /* Puts the badge's centre on the title's centre inside the step's surface. */
  margin-top: 0.625rem;
  transition: background-color 0.2s ease, color 0.2s ease;
}

.rc-step-marker::before {
  content: counter(rc-step);
}

.rc-step:hover .rc-step-marker {
  background: hsl(var(--rc-accent));
  color: hsl(var(--rc-accent-foreground));
}

/* No border: a soft surface like `Card.vue`, a little deeper on hover. */
.rc-step-content {
  flex: 1;
  min-width: 0;
  padding: 0.875rem 1.125rem 1rem;
  border-radius: 0.875rem;
  background-color: hsl(var(--secondary) / 0.85);
  transition: background-color 0.2s ease;
}

.dark .rc-step-content {
  background-color: hsl(var(--secondary) / 0.55);
}

.rc-step:hover .rc-step-content {
  background-color: hsl(var(--rc-accent) / 0.08);
}

.rc-step-title {
  display: flex;
  align-items: center;
  gap: 0.5rem;
  margin-bottom: 0.375rem;
  font-weight: 600;
  font-size: 1.0625rem;
  line-height: 1.5rem;
  color: hsl(var(--foreground));
}

.rc-step-icon {
  font-size: 1rem;
  color: hsl(var(--rc-accent-text));
}

.rc-step-body {
  font-size: 0.9375rem;
  line-height: 1.7;
  color: hsl(var(--foreground) / 0.8);
}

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
  .rc-step-marker,
  .rc-step-content,
  .rc-step-body a {
    transition: none;
  }
}
</style>
