/**
 * Captures the landing scene behind the OG cards into `scenes/dark-<focus>.webp`, one per
 * kind a card can light. The build only reads these files, so it needs no browser; run this
 * again after the scene changes:
 *
 *   pnpm --filter @rc-js/docs og:scenes
 *
 * It starts the VitePress dev server and a headless Chrome (`CHROME_PATH`, or the usual
 * install path), opens the landing page in the dark theme with motion off, hides everything
 * over the scene except its edge blur, lights one kind at a time, and saves the stage at 2x.
 */

import type { SceneFocus } from './focus.ts'

import { spawn } from 'node:child_process'
import { mkdtemp, rm, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'

import { createServer } from 'vitepress'

import { cardHeight, cardWidth, sceneURL } from './card.ts'
import { sceneFocuses } from './focus.ts'

/** The theme's nav bar; the stage sits under it (`top-[68px]` in `Home.vue`). */
const headerHeight = 68
const scale = 2

const chromePath = process.env.CHROME_PATH
  ?? (process.platform === 'darwin' ? '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome' : 'google-chrome')

// Everything layered over the canvas: the left wash, labels, hover card, rail, stats, and
// the hero and chapter text. The nav bar sits above the clip anyway.
const hideOverlays = `
  .rc-factory ~ div:not(.rc-factory-blur), .rc-factory ~ nav, .rc-factory ~ dl, section > div:not(.sticky) { visibility: hidden !important; }
`

const sleep = (ms: number) => new Promise(resolve => setTimeout(resolve, ms))

async function launchChrome() {
  const profile = await mkdtemp(join(tmpdir(), 'rc-og-chrome-'))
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
      // Chrome keeps writing its profile until it exits.
      await exited
      await rm(profile, { recursive: true, force: true, maxRetries: 5 })
    },
  }
}

/** A minimal Chrome DevTools Protocol session on one new tab. */
async function openTab(origin: string) {
  const target = await (await fetch(`${origin}/json/new?about:blank`, { method: 'PUT' })).json() as { webSocketDebuggerUrl: string }
  const socket = new WebSocket(target.webSocketDebuggerUrl)
  await new Promise(resolve => socket.addEventListener('open', resolve, { once: true }))

  let id = 0
  const pending = new Map<number, (result: any) => void>()
  socket.addEventListener('message', (event) => {
    const message = JSON.parse(String(event.data))
    if (message.method === 'Runtime.exceptionThrown')
      console.warn('[og-image] Page threw', message.params.exceptionDetails.text)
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

// NOTICE: `Home.vue` exposes no hook for the capture, so the script reaches its `highlight`
// through the component instance Vue's dev build hangs on each element. This only works on
// the dev server, which is why the script starts one.
const findHome = `(() => {
  let c = document.querySelector('canvas.rc-factory')?.__vueParentComponent
  while (c && !c.setupState?.highlight) c = c.parent
  return c?.setupState
})()`

async function capture(url: string) {
  const chrome = await launchChrome()
  try {
    const tab = await openTab(chrome.origin)
    await tab.send('Page.enable')
    await tab.send('Runtime.enable')
    await tab.send('Emulation.setDeviceMetricsOverride', { width: cardWidth, height: cardHeight + headerHeight, deviceScaleFactor: scale, mobile: false })
    // The theme's appearance and the site's reduce-motion switch; motion off builds the floor at once.
    await tab.send('Page.addScriptToEvaluateOnNewDocument', {
      source: `localStorage.setItem('vitepress-theme-appearance', 'dark'); localStorage.setItem('docs:settings/reduce-motion', 'true')`,
    })
    await tab.send('Page.navigate', { url })

    // The scene loads three.js after the page is interactive; wait until it is built.
    for (let tries = 0; !(await tab.evaluate(`!!${findHome}?.factory`)); tries++) {
      if (tries > 120)
        throw new Error('The landing scene did not start in 60s')
      await sleep(500)
    }
    await sleep(2000)
    await tab.evaluate(`document.head.append(Object.assign(document.createElement('style'), { textContent: ${JSON.stringify(hideOverlays)} }))`)

    for (const focus of sceneFocuses as SceneFocus[]) {
      await tab.evaluate(`${findHome}.highlight(${focus === 'none' ? 'null' : JSON.stringify(focus)})`)
      // Labels and the fade settle on the next frames.
      await sleep(800)
      const shot = await tab.send('Page.captureScreenshot', {
        format: 'webp',
        quality: 86,
        clip: { x: 0, y: headerHeight, width: cardWidth, height: cardHeight, scale: 1 },
      })
      await writeFile(sceneURL(focus), Buffer.from(shot.data, 'base64'))
      console.info(`[og-image] Captured ${fileURLToPath(sceneURL(focus))}`)
    }
    tab.close()
  }
  finally {
    await chrome.close()
  }
}

const server = await createServer(fileURLToPath(new URL('../../..', import.meta.url)), { host: '127.0.0.1' })
await server.listen()
try {
  const base = server.resolvedUrls?.local[0] ?? 'http://127.0.0.1:5173/'
  await capture(new URL('en/', base).href)
}
finally {
  await server.close()
}
