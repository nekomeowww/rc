<script setup lang="ts">
import Card from '../Card.vue'

/** One labelled fact on a protocol card, such as the port or the caller auth. */
export interface ProtocolFact {
  label: string
  /** Plain text. Words in backticks render as inline code. */
  value: string
}

export interface Protocol {
  icon: string
  title: string
  /** Relative Markdown link of the protocol page. */
  link: string
  /** One sentence: what the protocol is. */
  summary: string
  facts: ProtocolFact[]
}

/** A group of protocols that share one network path into the Workspace. */
export interface ProtocolLane {
  /** Lane heading, such as "Kubernetes API". */
  title: string
  /** Short line under the heading: what the path needs. Words in backticks render as inline code. */
  hint: string
  icon: string
  protocols: Protocol[]
}

defineProps<{
  lanes: ProtocolLane[]
}>()

/** Splits text on backticks so that odd segments render as `<code>`. */
function segments(text: string) {
  return text.split('`').map((part, index) => ({ part, code: index % 2 === 1 }))
}
</script>

<template>
  <div class="rc-protocols not-prose">
    <section v-for="lane in lanes" :key="lane.title" class="rc-protocols-lane">
      <header class="rc-protocols-lane-head">
        <span class="rc-protocols-lane-icon" aria-hidden="true"><span :class="lane.icon" /></span>
        <span class="rc-protocols-lane-title">{{ lane.title }}</span>
        <span class="rc-protocols-lane-hint"><component :is="segment.code ? 'code' : 'span'" v-for="(segment, index) in segments(lane.hint)" :key="index">{{ segment.part }}</component></span>
      </header>
      <div class="rc-protocols-grid" :class="{ 'is-single': lane.protocols.length === 1 }">
        <Card
          v-for="protocol in lane.protocols"
          :key="protocol.title"
          :icon="protocol.icon"
          :title="protocol.title"
          :link="protocol.link"
        >
          <p class="rc-protocols-summary">
            <component :is="segment.code ? 'code' : 'span'" v-for="(segment, index) in segments(protocol.summary)" :key="index">{{ segment.part }}</component>
          </p>
          <dl class="rc-protocols-facts">
            <div v-for="fact in protocol.facts" :key="fact.label" class="rc-protocols-fact">
              <dt>{{ fact.label }}</dt>
              <dd>
                <component :is="segment.code ? 'code' : 'span'" v-for="(segment, index) in segments(fact.value)" :key="index">{{ segment.part }}</component>
              </dd>
            </div>
          </dl>
        </Card>
      </div>
    </section>
  </div>
</template>

<style scoped>
.rc-protocols {
  display: flex;
  flex-direction: column;
  gap: 1.5rem;
  margin: 1.5rem 0 2rem;
}

.rc-protocols-lane {
  padding: 0.875rem;
  border-radius: 1.125rem;
  /*
   * No outline: a neutral panel groups the lane, and its cards sit on it in the page
   * colour, the same panel and card levels as `ComponentGrid.vue`. A violet wash under a
   * grey card left the two almost the same lightness, so the card did not separate.
   */
  background: hsl(var(--muted) / 0.7);
}

.rc-protocols-lane-head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.5rem 0.625rem;
  margin: 0 0.25rem 0.875rem;
}

.rc-protocols-lane-icon {
  display: inline-flex;
  font-size: 1rem;
  color: hsl(var(--rc-accent-text));
}

.rc-protocols-lane-title {
  font-weight: 600;
  font-size: 0.875rem;
  color: hsl(var(--foreground));
}

.rc-protocols-lane-hint {
  font-size: 0.8125rem;
  color: hsl(var(--muted-foreground));
}

.rc-protocols-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(min(100%, 15rem), 1fr));
  gap: 0.875rem;
}

/* A lane with one protocol uses the full width and lays its facts out in columns. */
.rc-protocols-grid.is-single {
  grid-template-columns: 1fr;
}

/*
 * The card is a step lighter than the panel in both modes, so the surface alone sets it
 * apart; no border and no shadow. Hover keeps the accent tint of `Card.vue` on the new surface.
 */
.rc-protocols-grid :deep(.rc-card) {
  background-color: hsl(var(--background));
}

.rc-protocols-grid :deep(.rc-card.is-link:hover),
.rc-protocols-grid :deep(.rc-card.is-link:focus-visible) {
  background-color: color-mix(in srgb, hsl(var(--rc-accent)) 6%, hsl(var(--background)));
}

.rc-protocols-grid.is-single .rc-protocols-facts {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 9rem), 1fr));
  gap: 0.75rem 1rem;
}

/* Spacing, not a rule, separates the facts from the summary: muted labels, foreground values. */
.rc-protocols-facts {
  display: flex;
  flex-direction: column;
  gap: 0.625rem;
  margin: 0.875rem 0 0;
}

.rc-protocols-fact dt {
  font-size: 0.75rem;
  font-weight: 500;
  line-height: 1.4;
  color: hsl(var(--muted-foreground));
}

.rc-protocols-fact dd {
  margin: 0.125rem 0 0;
  font-size: 0.8125rem;
  line-height: 1.5;
  color: hsl(var(--foreground));
}

.rc-protocols code {
  font-size: 0.75rem;
}
</style>

<style>
/*
 * Unscoped: dark mode is a class on `<html>`, outside this component, and the card is a
 * child component, so a scoped `:global(.dark) ... :deep()` selector would not compile.
 */
html.dark .rc-protocols-lane {
  background: hsl(var(--muted) / 0.5);
}

html.dark .rc-protocols-grid .rc-card {
  background-color: hsl(var(--foreground) / 0.07);
  box-shadow: none;
}

html.dark .rc-protocols-grid .rc-card.is-link:hover,
html.dark .rc-protocols-grid .rc-card.is-link:focus-visible {
  background-color: hsl(var(--rc-accent) / 0.14);
}
</style>
