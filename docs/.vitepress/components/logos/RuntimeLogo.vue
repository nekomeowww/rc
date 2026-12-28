<script setup lang="ts">
import { withBase } from 'vitepress'
import { computed } from 'vue'

/**
 * The mark of a container runtime rc can schedule Workspaces on. None of them are in the
 * installed Iconify sets, so the files come from the projects themselves; where each one
 * came from is in `content/public/logos/runtimes/SOURCES.md`.
 */
export type RuntimeLogoName = 'runc' | 'gvisor' | 'kata-containers' | 'sysbox'

const FILES: Record<RuntimeLogoName, string> = {
  'runc': 'runc.svg',
  'gvisor': 'gvisor.png',
  'kata-containers': 'kata-containers.png',
  'sysbox': 'sysbox.png',
}

const ALT: Record<RuntimeLogoName, string> = {
  'runc': 'runc (Open Container Initiative)',
  'gvisor': 'gVisor',
  'kata-containers': 'Kata Containers',
  'sysbox': 'Sysbox',
}

const props = defineProps<{
  name: RuntimeLogoName
  /** Width and height in CSS pixels. */
  size?: number
}>()

const src = computed(() => withBase(`/logos/runtimes/${FILES[props.name]}`))
</script>

<template>
  <img
    class="rc-runtime-logo"
    :class="`is-${name}`"
    :src="src"
    :width="size ?? 28"
    :height="size ?? 28"
    :alt="ALT[name]"
    loading="lazy"
    decoding="async"
  >
</template>

<style>
.rc-runtime-logo {
  display: block;
  flex: none;
  object-fit: contain;
}

/*
 * The OCI mark is grey on dark navy, and the navy disappears on a dark page. Inverting and
 * turning the hue half a circle keeps the two tones apart and makes the navy a light blue.
 */
.dark .rc-runtime-logo.is-runc {
  filter: invert(1) hue-rotate(180deg);
}
</style>
