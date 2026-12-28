<script setup lang="ts">
import type { PhaseDemoLabels } from './types'

import { computed, reactive } from 'vue'

/*
 * A small simulation of the reconcilex quick-start table (pkg/k8s/reconcilex/README.md):
 * ImageResolved and PodReady count toward Ready, PodReady needs ImageResolved, and
 * Outdated has the FalseIsHealthy polarity. The reader flips each Observe result and
 * sees which Act steps run, the condition each phase writes, and the derived Ready.
 * The rules follow the README: an unhealthy need blocks Act, a healthy observation stays
 * healthy while blocked, an unhealthy one becomes reason Blocked, and Ready copies the
 * first counted condition that is not healthy, in ConditionSet.Types order.
 */
const props = defineProps<{
  labels?: Partial<PhaseDemoLabels>
}>()

const defaults: PhaseDemoLabels = {
  phase: 'Phase',
  observation: 'Observe returns',
  act: 'Act',
  condition: 'Condition written',
  healthy: 'Healthy',
  unhealthy: 'Unhealthy',
  runs: 'runs',
  blocked: 'blocked',
  noAct: 'no Act step',
  needs: 'needs',
  notCounted: 'does not count toward Ready',
  ready: 'Derived Ready',
  reset: 'Reset',
  caption: 'Click an observation to flip it. Reasons are examples.',
}

const t = computed(() => ({ ...defaults, ...props.labels }))

const healthy = reactive({
  ImageResolved: true,
  PodReady: true,
  Outdated: true,
})

type Name = keyof typeof healthy

interface Cond {
  status: 'True' | 'False'
  reason: string
  message?: string
  ok: boolean
}

interface Row {
  name: Name
  needs?: Name
  counts: boolean
  falseIsHealthy?: boolean
  hasAct: boolean
  act?: 'runs' | 'blocked'
  cond: Cond
}

const rows = computed<Row[]>(() => {
  const image: Cond = healthy.ImageResolved
    ? { status: 'True', reason: 'Resolved', ok: true }
    : { status: 'False', reason: 'ImageNotFound', message: 'image tag not found', ok: false }

  const needOk = image.ok
  let pod: Cond
  if (healthy.PodReady)
    pod = { status: 'True', reason: 'PodRunning', ok: true }
  else if (!needOk)
    pod = { status: 'False', reason: 'Blocked', message: `Waiting for ImageResolved: ${image.message}`, ok: false }
  else
    pod = { status: 'False', reason: 'PodPending', message: 'Pod is pending', ok: false }

  const outdated: Cond = healthy.Outdated
    ? { status: 'False', reason: 'UpToDate', ok: true }
    : { status: 'True', reason: 'SpecChanged', ok: false }

  return [
    { name: 'ImageResolved', counts: true, hasAct: false, cond: image },
    { name: 'PodReady', needs: 'ImageResolved', counts: true, hasAct: true, act: needOk ? 'runs' : 'blocked', cond: pod },
    { name: 'Outdated', counts: false, falseIsHealthy: true, hasAct: false, cond: outdated },
  ]
})

const ready = computed<Cond>(() => {
  const first = rows.value.find(row => row.counts && !row.cond.ok)
  if (!first)
    return { status: 'True', reason: 'Ready', ok: true }

  return { status: 'False', reason: first.cond.reason, message: first.cond.message, ok: false }
})

function reset() {
  healthy.ImageResolved = true
  healthy.PodReady = true
  healthy.Outdated = true
}
</script>

<template>
  <figure class="rc-phase not-prose">
    <div class="rc-phase-scroll">
      <table class="rc-phase-table">
        <thead>
          <tr>
            <th>{{ t.phase }}</th>
            <th>{{ t.observation }}</th>
            <th>{{ t.act }}</th>
            <th>{{ t.condition }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="row in rows" :key="row.name">
            <td>
              <div class="rc-phase-name">
                {{ row.name }}
              </div>
              <div class="rc-phase-meta">
                <span v-if="row.needs">{{ t.needs }} <code>{{ row.needs }}</code></span>
                <span v-if="row.falseIsHealthy"><code>FalseIsHealthy</code></span>
                <span v-if="!row.counts">{{ t.notCounted }}</span>
              </div>
            </td>
            <td>
              <button
                type="button"
                class="rc-phase-toggle"
                :class="healthy[row.name] ? 'is-ok' : 'is-bad'"
                :aria-pressed="!healthy[row.name]"
                @click="healthy[row.name] = !healthy[row.name]"
              >
                <span :class="healthy[row.name] ? 'i-lucide-circle-check' : 'i-lucide-circle-alert'" aria-hidden="true" />
                {{ healthy[row.name] ? t.healthy : t.unhealthy }}
              </button>
            </td>
            <td>
              <span v-if="!row.hasAct" class="rc-phase-act is-none">{{ t.noAct }}</span>
              <span v-else class="rc-phase-act" :class="row.act === 'runs' ? 'is-runs' : 'is-blocked'">
                <span :class="row.act === 'runs' ? 'i-lucide-play' : 'i-lucide-pause'" aria-hidden="true" />
                {{ row.act === 'runs' ? t.runs : t.blocked }}
              </span>
            </td>
            <td>
              <div class="rc-phase-cond" :class="row.cond.ok ? 'is-ok' : 'is-bad'">
                <code>{{ row.name }}={{ row.cond.status }}</code>
                <span class="rc-phase-reason">{{ row.cond.reason }}</span>
              </div>
              <div v-if="row.cond.message" class="rc-phase-message">
                {{ row.cond.message }}
              </div>
            </td>
          </tr>
        </tbody>
        <tfoot>
          <tr>
            <td colspan="3" class="rc-phase-ready-label">
              <span class="i-lucide-sigma" aria-hidden="true" />
              {{ t.ready }}
            </td>
            <td>
              <div class="rc-phase-cond" :class="ready.ok ? 'is-ok' : 'is-bad'" aria-live="polite">
                <code>Ready={{ ready.status }}</code>
                <span class="rc-phase-reason">{{ ready.reason }}</span>
              </div>
              <div v-if="ready.message" class="rc-phase-message">
                {{ ready.message }}
              </div>
            </td>
          </tr>
        </tfoot>
      </table>
    </div>
    <figcaption class="rc-phase-caption">
      <span>{{ t.caption }}</span>
      <button type="button" class="rc-phase-reset" @click="reset">
        <span class="i-lucide-rotate-ccw" aria-hidden="true" />
        {{ t.reset }}
      </button>
    </figcaption>
  </figure>
</template>

<style scoped>
.rc-phase {
  margin: 1.5rem 0;
  border-radius: 0.875rem;
  /* No outer border: a soft surface like `Card.vue`. Thin rules only divide the rows. */
  background: hsl(var(--secondary) / 0.85);
  overflow: hidden;
}

.rc-phase-scroll {
  overflow-x: auto;
}

.rc-phase-table {
  display: table;
  width: 100%;
  margin: 0;
  border: 0;
  border-collapse: collapse;
  font-size: 0.875rem;
}

.rc-phase-table th {
  padding: 0.625rem 0.875rem;
  border-bottom: 1px solid hsl(var(--border) / 0.8);
  text-align: left;
  font-size: 0.75rem;
  font-weight: 600;
  color: hsl(var(--muted-foreground));
}

.rc-phase-table td {
  padding: 0.75rem 0.875rem;
  border-bottom: 1px solid hsl(var(--border) / 0.8);
  vertical-align: top;
}

.rc-phase-table tfoot td {
  border-bottom: none;
  background: hsl(var(--rc-accent) / 0.05);
}

.rc-phase-name {
  font-family: var(--vp-font-family-mono, ui-monospace, monospace);
  font-weight: 600;
  color: hsl(var(--foreground));
}

.rc-phase-meta {
  display: flex;
  flex-wrap: wrap;
  gap: 0.25rem 0.625rem;
  margin-top: 0.25rem;
  font-size: 0.75rem;
  color: hsl(var(--muted-foreground));
}

.rc-phase-toggle {
  display: inline-flex;
  align-items: center;
  gap: 0.375rem;
  padding: 0.25rem 0.625rem;
  border: 0;
  border-radius: 999px;
  font-size: 0.8125rem;
  font-weight: 500;
  white-space: nowrap;
  transition: background-color 0.2s ease, color 0.2s ease;
}

.rc-phase-toggle.is-ok {
  background: hsl(var(--rc-accent) / 0.14);
  color: hsl(var(--rc-accent-text));
}

.rc-phase-toggle.is-bad {
  background: hsl(var(--muted-foreground) / 0.12);
  color: hsl(var(--foreground));
}

.rc-phase-toggle:focus-visible,
.rc-phase-reset:focus-visible {
  outline: 2px solid hsl(var(--rc-accent) / 0.6);
  outline-offset: 2px;
}

.rc-phase-act {
  display: inline-flex;
  align-items: center;
  gap: 0.375rem;
  font-size: 0.8125rem;
  white-space: nowrap;
}

.rc-phase-act.is-runs {
  color: hsl(var(--rc-accent-text));
  font-weight: 600;
}

.rc-phase-act.is-blocked {
  color: hsl(var(--foreground));
  font-weight: 600;
}

.rc-phase-act.is-none {
  color: hsl(var(--muted-foreground));
  font-style: italic;
}

.rc-phase-cond {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.375rem;
}

.rc-phase-cond code {
  padding: 0.0625rem 0.375rem;
  border: 0;
  border-radius: 0.375rem;
  font-size: 0.8125rem;
  white-space: nowrap;
  transition: background-color 0.2s ease, color 0.2s ease;
}

.rc-phase-cond.is-ok code {
  background: hsl(var(--rc-accent) / 0.12);
  color: hsl(var(--rc-accent-text));
}

.rc-phase-cond.is-bad code {
  background: hsl(var(--muted-foreground) / 0.16);
  color: hsl(var(--foreground));
}

.rc-phase-reason {
  font-size: 0.8125rem;
  color: hsl(var(--muted-foreground));
}

.rc-phase-message {
  margin-top: 0.25rem;
  font-size: 0.75rem;
  color: hsl(var(--muted-foreground));
}

.rc-phase-ready-label {
  font-weight: 600;
  color: hsl(var(--foreground));
}

.rc-phase-ready-label span {
  /* UnoCSS icons set no `display`, and an inline span ignores the icon's width. */
  display: inline-block;
  margin-right: 0.375rem;
  vertical-align: -0.125em;
  color: hsl(var(--rc-accent-text));
}

.rc-phase-caption {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 0.5rem;
  padding: 0.5rem 0.875rem;
  border-top: 1px solid hsl(var(--border) / 0.8);
  font-size: 0.8125rem;
  color: hsl(var(--muted-foreground));
}

.rc-phase-reset {
  display: inline-flex;
  align-items: center;
  gap: 0.375rem;
  padding: 0.125rem 0.5rem;
  border-radius: 999px;
  color: hsl(var(--muted-foreground));
  transition: color 0.2s ease;
}

.rc-phase-reset:hover {
  color: hsl(var(--rc-accent-text));
}

@media (prefers-reduced-motion: reduce) {
  .rc-phase-toggle,
  .rc-phase-cond code,
  .rc-phase-reset {
    transition: none;
  }
}
</style>

<style>
/* Unscoped: dark mode is a class on `<html>`. */
.dark .rc-phase {
  background: hsl(var(--secondary) / 0.55);
}
</style>
