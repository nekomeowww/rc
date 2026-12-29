/**
 * Renders `docs/images/cover-light.webp` and `docs/images/cover-dark.webp` for the repository
 * README from the live 3D factory scene on the docs landing page, matching the docs site's
 * palette, typography (`Allo`), and isometric composition.
 *
 * Run again whenever the landing scene or hero copy changes:
 *
 *   pnpm --filter @rc-js/docs readme:cover
 */

import { spawn } from 'node:child_process'
import { mkdtemp, readFile, rm, writeFile } from 'node:fs/promises'
import { createRequire } from 'node:module'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'

import { render } from 'takumi-js'
import { createServer } from 'vitepress'

const headerHeight = 68
const bannerWidth = 1600
const bannerHeight = 640
const sceneWidth = 1400
const sceneHeight = 700
const captureScale = 2

const chromePath = process.env.CHROME_PATH
  ?? (process.platform === 'darwin' ? '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome' : 'google-chrome')

const hideOverlays = `
  .rc-factory ~ div:not(.rc-factory-blur), .rc-factory ~ nav, .rc-factory ~ dl, section > div:not(.sticky) { visibility: hidden !important; }
`

const findHome = `(() => {
  let c = document.querySelector('canvas.rc-factory')?.__vueParentComponent
  while (c && !c.setupState?.highlight) c = c.parent
  return c?.setupState
})()`

const sleep = (ms: number) => new Promise(resolve => setTimeout(resolve, ms))

type Theme = 'light' | 'dark'

interface Palette {
  background: string
  foreground: string
  muted: string
  accent: string
  logo: string
  pillBg: string
  pillBorder: string
  pillText: string
  frameBorder: string
}

const palettes: Record<Theme, Palette> = {
  light: {
    background: '#ffffff',
    foreground: '#09090b',
    muted: '#52525b',
    accent: '#7c3aed',
    logo: '#1c1236',
    pillBg: '#f4f4f5',
    pillBorder: '#e4e4e7',
    pillText: '#52525b',
    frameBorder: '#e4e4e7',
  },
  dark: {
    background: '#0c0c0e',
    foreground: '#fafafa',
    muted: '#a1a1aa',
    accent: '#a78bfa',
    logo: '#f4f0ff',
    pillBg: '#18181b',
    pillBorder: '#27272a',
    pillText: '#a1a1aa',
    frameBorder: '#27272a',
  },
}

function logoSVG(stroke: string): string {
  return `<svg width="56" height="28" viewBox="0 0 126 64" fill="none"><g stroke="${stroke}" stroke-width="16"><path d="M8 64V30A22 22 0 0 1 30 8H50"/><path d="M126 8H90A22 22 0 0 0 68 30V34A22 22 0 0 0 90 56H126"/></g></svg>`
}

function bannerMarkup(theme: Theme): string {
  const p = palettes[theme]
  const bg = p.background

  return `<div style="display:flex;position:relative;width:${bannerWidth}px;height:${bannerHeight}px;background:${bg};border:1px solid ${p.frameBorder};border-radius:20px;font-family:Allo;overflow:hidden">
  <img src="scene" style="position:absolute;right:-32px;top:-28px;width:1280px;height:696px;object-fit:cover" />
  <div style="position:absolute;left:0;top:0;width:760px;height:${bannerHeight}px;background-image:linear-gradient(90deg,${bg} 0%,${bg} 50%,transparent 100%)"></div>
  <div style="position:absolute;left:0;top:0;width:${bannerWidth}px;height:84px;background-image:linear-gradient(180deg,${bg} 0%,transparent 100%)"></div>
  <div style="position:absolute;left:0;bottom:0;width:${bannerWidth}px;height:84px;background-image:linear-gradient(0deg,${bg} 0%,transparent 100%)"></div>
  <div style="position:absolute;right:0;top:0;width:88px;height:${bannerHeight}px;background-image:linear-gradient(270deg,${bg} 0%,transparent 100%)"></div>
  <div style="position:absolute;left:80px;top:72px;bottom:72px;width:660px;display:flex;flex-direction:column;justify-content:space-between">
    <div style="display:flex;align-items:center;gap:18px">
      ${logoSVG(p.logo)}
      <div style="display:flex;align-items:center;padding:6px 16px;border-radius:9999px;background:${p.pillBg};border:1px solid ${p.pillBorder};font-size:17px;font-weight:500;color:${p.pillText}">Kubernetes-native · Apache-2.0</div>
    </div>
    <div style="display:flex;flex-direction:column;font-size:74px;font-weight:700;line-height:1.06;letter-spacing:-0.03em">
      <div style="color:${p.foreground}">The building blocks</div>
      <div style="color:${p.accent}">of a software factory</div>
    </div>
    <div style="display:flex;align-items:center;gap:12px;font-size:17px;font-weight:500;color:${p.muted}">
      <span>Repositories</span>
      <span>·</span>
      <span>Worktrees</span>
      <span>·</span>
      <span>Environments</span>
      <span>·</span>
      <span>Workspaces</span>
      <span>·</span>
      <span>Gateway</span>
    </div>
  </div>
</div>`
}

async function launchChrome() {
  const profile = await mkdtemp(join(tmpdir(), 'rc-readme-chrome-'))
  const chrome = spawn(chromePath, [
    '--headless=new',
    '--remote-debugging-port=0',
    `--user-data-dir=${profile}`,
    '--hide-scrollbars',
    'about:blank',
  ], { stdio: ['ignore', 'ignore', 'pipe'] })

  const endpoint = await new Promise<string>((resolve, reject) => {
    let log = ''
    chrome.stderr.on('data', (chunk: Buffer) => {
      log += chunk
      const match = /DevTools listening on (ws:\/\/\S+)/.exec(log)
      if (match)
        resolve(match[1])
    })
    chrome.on('exit', code => reject(new Error(`Chrome exited with ${code}: ${log}`)))
  })

  return {
    origin: new URL(endpoint).origin.replace('ws:', 'http:'),
    async close() {
      const exited = new Promise(resolve => chrome.once('exit', resolve))
      chrome.kill()
      await exited
      await rm(profile, { recursive: true, force: true, maxRetries: 5 })
    },
  }
}

async function openTab(origin: string) {
  const target = await (await fetch(`${origin}/json/new?about:blank`, { method: 'PUT' })).json() as { webSocketDebuggerUrl: string }
  const socket = new WebSocket(target.webSocketDebuggerUrl)
  await new Promise(resolve => socket.addEventListener('open', resolve, { once: true }))

  let id = 0
  const pending = new Map<number, (result: any) => void>()
  socket.addEventListener('message', (event) => {
    const message = JSON.parse(String(event.data))
    if (message.method === 'Runtime.exceptionThrown')
      console.warn('[readme-cover] Page threw', message.params.exceptionDetails.text)
    pending.get(message.id)?.(message.result)
    pending.delete(message.id)
  })

  const send = (method: string, params: object = {}) => new Promise<any>((resolve) => {
    pending.set(++id, resolve)
    socket.send(JSON.stringify({ id, method, params }))
  })
  const evaluate = async (expression: string) => (await send('Runtime.evaluate', { expression, returnByValue: true }))?.result?.value

  return { send, evaluate, close: () => socket.close() }
}

async function captureScene(chromeOrigin: string, url: string, theme: Theme): Promise<Buffer> {
  const tab = await openTab(chromeOrigin)
  try {
    await tab.send('Page.enable')
    await tab.send('Runtime.enable')
    await tab.send('Emulation.setDeviceMetricsOverride', {
      width: sceneWidth,
      height: sceneHeight + headerHeight,
      deviceScaleFactor: captureScale,
      mobile: false,
    })
    await tab.send('Emulation.setEmulatedMedia', {
      features: [{ name: 'prefers-color-scheme', value: theme }],
    })
    await tab.send('Page.addScriptToEvaluateOnNewDocument', {
      source: `localStorage.setItem('vitepress-theme-appearance', ${JSON.stringify(theme)}); localStorage.setItem('docs:settings/reduce-motion', 'true');`,
    })
    await tab.send('Page.navigate', { url })

    for (let tries = 0; !(await tab.evaluate(`!!${findHome}?.factory`)); tries++) {
      if (tries > 120)
        throw new Error(`Landing scene did not start in 60s (${theme})`)
      await sleep(500)
    }
    await sleep(2000)
    await tab.evaluate(`document.head.append(Object.assign(document.createElement('style'), { textContent: ${JSON.stringify(hideOverlays)} }))`)
    await tab.evaluate(`${findHome}.highlight(null)`)
    await sleep(800)

    const shot = await tab.send('Page.captureScreenshot', {
      format: 'png',
      clip: { x: 0, y: headerHeight, width: sceneWidth, height: sceneHeight, scale: 1 },
    })
    return Buffer.from(shot.data, 'base64')
  }
  finally {
    tab.close()
  }
}

const require = createRequire(import.meta.url)

async function main() {
  const alloFont = await readFile(require.resolve('allo-font/fonts/webfonts/AlloVariable.woff2'))
  const docsRoot = fileURLToPath(new URL('..', import.meta.url))
  const server = await createServer(docsRoot, { host: '127.0.0.1' })
  await server.listen()

  const chrome = await launchChrome()
  try {
    const base = server.resolvedUrls?.local[0] ?? 'http://127.0.0.1:5173/'
    const url = new URL('en/', base).href

    for (const theme of ['light', 'dark'] as const) {
      const scenePng = await captureScene(chrome.origin, url, theme)
      const out = await render(bannerMarkup(theme), {
        width: bannerWidth,
        height: bannerHeight,
        fonts: [{ name: 'Allo', data: alloFont }],
        images: [{ src: 'scene', data: scenePng }],
        format: 'webp',
        quality: 90,
      })
      const target = fileURLToPath(new URL(`../images/cover-${theme}.webp`, import.meta.url))
      await writeFile(target, Buffer.from(out))
      console.info(`[readme-cover] Rendered ${target} (${(out.byteLength / 1024).toFixed(1)} KiB)`)
    }
  }
  finally {
    await chrome.close()
    await server.close()
  }
}

await main()
process.exit(0)
