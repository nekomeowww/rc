---
layout: page
sidebar: false
---

<script setup lang="ts">
import { inBrowser } from 'vitepress'

// NOTICE: the deployed site redirects `/` with `public/_redirects`; this covers `vitepress dev`
// and hosts that ignore `_redirects`.
if (inBrowser) {
  const preferred = navigator.languages.some(language => language.toLowerCase().startsWith('zh')) ? '/zh-Hans/' : '/en/'
  location.replace(preferred)
}
</script>

Redirecting to the [English documentation](/en/) · [简体中文文档](/zh-Hans/)
