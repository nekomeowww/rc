/**
 * Site messages keyed by locale, merged over the theme messages by `createTheme`.
 *
 * Every `<locale>/<area>.yaml` becomes `rc.<area>` in that locale, so a component reads
 * `t('rc.deploy.next')` from `locales/en/deploy.yaml` and `locales/zh-Hans/deploy.yaml`.
 */
const files = import.meta.glob<Record<string, unknown> | null>('./*/*.yaml', { eager: true, import: 'default' })

export const messages: Record<string, { rc: Record<string, unknown> }> = {}

for (const [path, content] of Object.entries(files)) {
  const [, locale, area] = path.match(/^\.\/([^/]+)\/([^/]+)\.yaml$/)!
  const entry = messages[locale] ??= { rc: {} }
  // An empty YAML file loads as null.
  entry.rc[area] = content ?? {}
}
