import { presetAiriTheme, themeContentGlobs } from '@proj-airi/vitepress-theme/unocss'
import { readFileSync } from 'node:fs'

import { defineConfig, transformerDirectives, transformerVariantGroup } from 'unocss'

// NOTICE: sidebar icons are class names inside `.vitepress/config.ts`, which the content
// filesystem scan does not pick up reliably, so an icon that appears nowhere else in the
// site would ship without CSS. Safelist every `i-lucide-*` class that the config names.
const sidebarIcons = [...new Set(readFileSync(new URL('./.vitepress/config.ts', import.meta.url), 'utf8').match(/i-lucide-[a-z0-9-]+/g) ?? [])]

// NOTICE: glossary icons and colours are data in `components/glossary/`, and `<Term>` renders
// them from a bound class, so safelist every class those files name. The files are read as
// text so the UnoCSS config never imports Vue code.
const glossaryDir = new URL('./.vitepress/components/glossary/', import.meta.url)
const glossaryFiles = ['terms/rc.ts', 'terms/kubernetes.ts', 'terms/tech.ts', 'tones.ts'].map(file => readFileSync(new URL(file, glossaryDir), 'utf8'))
const glossaryIcons = glossaryFiles.flatMap(text => text.match(/i-(?:mingcute|devicon|lucide)-[a-z0-9-]+/g) ?? [])
// The values of `toneClasses`: every quoted string in tones.ts that holds `text-` classes.
const glossaryTones = [...glossaryFiles[3].matchAll(/'([^']*\btext-[^']*)'/g)].flatMap(match => match[1].split(/\s+/))
const glossaryClasses = [...new Set([...glossaryIcons, ...glossaryTones])]

// LXGW 975 Yuan, cut down by `.vitepress/plugins/cjk-font.ts`, sits right after each Latin
// font, so Latin text keeps Allo and DM Mono and only Chinese characters fall through to it.
// NOTICE: kept as a literal instead of importing `CJK_FONT_FAMILY`, because the UnoCSS config
// loader would then pull `subset-font` and its native dependencies into every config load.
const cjk = '"LXGW 975 Yuan SC"'
const emoji = '"Apple Color Emoji", "Segoe UI Emoji", "Segoe UI Symbol", "Noto Color Emoji"'
const sans = `"Allo", ${cjk}, ui-sans-serif, system-ui, sans-serif, ${emoji}`
const mono = `"DM Mono", ${cjk}, ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, "Liberation Mono", "Courier New", monospace`

export default defineConfig({
  content: {
    filesystem: [
      '.vitepress/**/*.{ts,vue}',
      'content/**/*.md',
      ...themeContentGlobs,
    ],
  },
  safelist: [...sidebarIcons, ...glossaryClasses],
  presets: [
    presetAiriTheme(),
  ],
  theme: {
    fontFamily: {
      'sans': `${cjk}, ui-sans-serif, system-ui, sans-serif, ${emoji}`,
      'sans-rounded': sans,
      'mono': mono,
    },
  },
  // NOTICE: `presetAiriTheme` sets the page font in its own preflight, not through `theme`, so
  // the stacks are repeated here. Config preflights come after preset preflights and win.
  preflights: [
    {
      getCSS: () => `html,:host{font-family:${sans};}code,kbd,samp,pre{font-family:${mono};}`,
    },
  ],
  transformers: [
    transformerDirectives(),
    transformerVariantGroup(),
  ],
})
