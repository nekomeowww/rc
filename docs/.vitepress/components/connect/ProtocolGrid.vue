<script setup lang="ts">
import BacktickText from '../BacktickText.vue'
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
</script>

<template>
  <!-- `--rc-card-code` sizes the inline code inside the cards' bodies (see `Card.vue`). -->
  <div
    :class="[
      'not-prose',
      'flex',
      'flex-col',
      'gap-6',
      'mt-6',
      'mb-8',
      '[--rc-card-code:0.75rem]',
    ]"
  >
    <!--
      No outline: a neutral panel groups the lane, and its cards sit on it in the page
      colour, the same panel and card levels as `ComponentGrid.vue`. A violet wash under a
      grey card left the two almost the same lightness, so the card did not separate.
    -->
    <section
      v-for="lane in lanes"
      :key="lane.title"
      :class="[
        'p-3.5',
        'rounded-[1.125rem]',
        'bg-muted/70',
        'dark:bg-muted/50',
      ]"
    >
      <header
        :class="[
          'flex',
          'flex-wrap',
          'items-center',
          'gap-x-2.5',
          'gap-y-2',
          'mx-1',
          'mt-0',
          'mb-3.5',
        ]"
      >
        <span :class="['inline-flex', 'text-[1rem]', 'text-[hsl(var(--rc-accent-text))]']" aria-hidden="true"><span :class="lane.icon" /></span>
        <span :class="['font-semibold', 'text-[0.875rem]', 'text-foreground']">{{ lane.title }}</span>
        <!-- NOTICE: `!` because `theme/rc.css` sizes inline code with a selector that outranks a utility. -->
        <span :class="['text-[0.8125rem]', 'text-muted-foreground']"><BacktickText :text="lane.hint" code-class="text-[0.75rem]!" /></span>
      </header>
      <!-- A lane with one protocol uses the full width and lays its facts out in columns. -->
      <div
        :class="[
          'grid',
          'gap-3.5',
          lane.protocols.length === 1 ? 'grid-cols-1' : 'grid-cols-[repeat(auto-fill,minmax(min(100%,15rem),1fr))]',
        ]"
      >
        <Card
          v-for="protocol in lane.protocols"
          :key="protocol.title"
          :icon="protocol.icon"
          :title="protocol.title"
          :link="protocol.link"
          surface="panel"
        >
          <p>
            <BacktickText :text="protocol.summary" />
          </p>
          <!-- Spacing, not a rule, separates the facts from the summary: muted labels, foreground values. -->
          <dl
            :class="[
              'mt-3.5',
              'mb-0',
              'mx-0',
              ...lane.protocols.length === 1
                ? [
                    'grid',
                    'grid-cols-[repeat(auto-fit,minmax(min(100%,9rem),1fr))]',
                    'gap-x-4',
                    'gap-y-3',
                  ]
                : [
                    'flex',
                    'flex-col',
                    'gap-2.5',
                  ],
            ]"
          >
            <div v-for="fact in protocol.facts" :key="fact.label">
              <dt :class="['text-[0.75rem]', 'font-medium', 'leading-[1.4]', 'text-muted-foreground']">
                {{ fact.label }}
              </dt>
              <dd :class="['mx-0', 'mb-0', 'mt-0.5', 'text-[0.8125rem]', 'leading-[1.5]', 'text-foreground']">
                <BacktickText :text="fact.value" />
              </dd>
            </div>
          </dl>
        </Card>
      </div>
    </section>
  </div>
</template>
