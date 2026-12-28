import yaml from 'unplugin-yaml/vite'
import { defineConfig } from 'vitest/config'

// Unit tests of the site's TypeScript: plans, data tables, composables, and locale files.
// Run with `pnpm --filter @rc-js/docs test`.
export default defineConfig({
  plugins: [
    yaml(),
  ],
  test: {
    include: [
      '.vitepress/**/*.test.ts',
    ],
  },
})
