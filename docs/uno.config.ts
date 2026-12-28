import { presetAiriTheme, themeContentGlobs } from '@proj-airi/vitepress-theme/unocss'
import { globSync, readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'

import { defineConfig, presetIcons, transformerDirectives, transformerVariantGroup } from 'unocss'

// NOTICE: sidebar icons are class names in the `_sidebar.yaml` files of `content/en`, which the
// content filesystem scan does not read, so an icon that appears nowhere else in the site would
// ship without CSS. Safelist every `i-lucide-*` class those files name.
const sidebarIcons = [...new Set(
  globSync('content/en/**/_sidebar.yaml', { cwd: fileURLToPath(new URL('.', import.meta.url)) })
    .flatMap(file => readFileSync(new URL(file, import.meta.url), 'utf8').match(/i-lucide-[a-z0-9-]+/g) ?? []),
)]

// NOTICE: glossary icons are data in `components/glossary/terms/`, and `<Term>` renders them
// from a bound class, so safelist every icon those files name. The files are read as text so
// the UnoCSS config never imports Vue code. (Tone colours are plain CSS in
// `components/glossary/tones.css`, and their text class is written in the components.)
const glossaryDir = new URL('./.vitepress/components/glossary/terms/', import.meta.url)
const glossaryFiles = ['rc.ts', 'kubernetes.ts', 'tech.ts'].map(file => readFileSync(new URL(file, glossaryDir), 'utf8'))
const glossaryClasses = [...new Set(glossaryFiles.flatMap(text => text.match(/i-(?:mingcute|devicon|lucide)-[a-z0-9-]+/g) ?? []))]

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
    // NOTICE: `@proj-airi/lobe-icons` is an Iconify JSON set that is not published as
    // `@iconify-json/*`, so the theme's icon preset cannot find it on its own. UnoCSS drops a
    // preset whose name it has already seen, and the theme already brings `presetIcons`, so
    // this one is renamed to load next to it.
    {
      ...presetIcons({
        collections: {
          'lobe-icons': () => JSON.parse(readFileSync(createRequire(import.meta.url).resolve('@proj-airi/lobe-icons/icons.json'), 'utf8')),
        },
      }),
      name: 'rc:lobe-icons',
    },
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
