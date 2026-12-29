import type { SceneFocus } from './focus.ts'

import { readFile } from 'node:fs/promises'
import { createRequire } from 'node:module'

import { render } from 'takumi-js'

export const cardWidth = 1200
export const cardHeight = 630

/** What one card shows. */
export interface Card {
  /** Folder labels or the home kicker, joined with ` · ` above the title. */
  trail: string[]
  title: string
  description: string
  focus: SceneFocus
}

// NOTICE: the cards use the dark theme only, the site's `theme-color`; one set of scenes keeps
// the committed images small. The colours are the dark values of `theme/rc.css`.
const palette = {
  background: '#0c0c0e',
  foreground: '#fafafa',
  muted: '#a1a1aa',
  logo: '#f4f0ff',
}

const escapeHTML = (text: string) => text.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')

/** The rc mark of `content/public/rc.svg`, inline so the card needs no file lookup. */
const logo = `<svg width="56" height="28" viewBox="0 0 126 64" fill="none"><g stroke="${palette.logo}" stroke-width="16"><path d="M8 64V30A22 22 0 0 1 30 8H50"/><path d="M126 8H90A22 22 0 0 0 68 30V34A22 22 0 0 0 90 56H126"/></g></svg>`

/**
 * Card markup for Takumi: the landing scene on the right, washed into the background on the
 * left, top, and bottom, and the text over the wash. Takumi lays out flexbox only, so every
 * element is `display:flex` or absolutely placed.
 */
export function cardMarkup(card: Card): string {
  const { background: bg } = palette
  const cjk = /[\u3400-\u9FFF]/.test(card.title)
  const long = cjk ? card.title.length > 24 : card.title.length > 42

  return `<div style="display:flex;position:relative;width:${cardWidth}px;height:${cardHeight}px;background:${bg};font-family:Allo, 'LXGW 975 Yuan SC'">
  <img src="scene" style="position:absolute;right:-24px;top:60px;width:1020px;height:536px" />
  <div style="position:absolute;left:0;top:0;width:720px;height:${cardHeight}px;background-image:linear-gradient(90deg,${bg} 0%,${bg} 55%,transparent 100%)"></div>
  <div style="position:absolute;left:0;top:0;width:${cardWidth}px;height:150px;background-image:linear-gradient(180deg,${bg} 0%,${bg} 40%,transparent 100%)"></div>
  <div style="position:absolute;left:0;bottom:0;width:${cardWidth}px;height:80px;background-image:linear-gradient(0deg,${bg} 0%,${bg} 30%,transparent 100%)"></div>
  <div style="position:absolute;left:72px;top:72px;bottom:64px;width:580px;display:flex;flex-direction:column">
    <div style="display:flex;align-items:center;gap:14px">
      ${logo}
      <div style="display:flex;font-size:22px;color:${palette.muted}">${escapeHTML(card.trail.join(' · '))}</div>
    </div>
    <div style="display:flex;flex-grow:1"></div>
    <div style="display:block;font-size:${long ? 48 : 58}px;font-weight:700;line-height:1.15;color:${palette.foreground};line-clamp:3;text-overflow:ellipsis;overflow:hidden">${escapeHTML(card.title)}</div>
    <div style="display:block;margin-top:24px;font-size:26px;line-height:1.5;color:${palette.muted};line-clamp:3;text-overflow:ellipsis;overflow:hidden">${escapeHTML(card.description)}</div>
  </div>
</div>`
}

const require = createRequire(import.meta.url)

/** The site's Latin face (Allo, variable) and its Chinese face (LXGW 975 Yuan). */
async function loadFonts() {
  const lxgw = (weight: number) => readFile(require.resolve(`@proj-airi/font-lxgw-975yuan/files/LXGW975YuanSC-${weight}W.ttf`))
  return [
    { name: 'Allo', data: await readFile(require.resolve('allo-font/fonts/webfonts/AlloVariable.woff2')) },
    { name: 'LXGW 975 Yuan SC', data: await lxgw(400), weight: 400 },
    { name: 'LXGW 975 Yuan SC', data: await lxgw(700), weight: 700 },
  ]
}

/** The captured landing scene of a focus; see `capture.ts`. */
export const sceneURL = (focus: SceneFocus) => new URL(`./scenes/dark-${focus}.webp`, import.meta.url)

/** Returns a function that renders cards as JPEG, loading the fonts and scenes once. */
export async function createCardRenderer() {
  const fonts = await loadFonts()
  const scenes = new Map<SceneFocus, Promise<Buffer>>()
  const scene = (focus: SceneFocus) => {
    if (!scenes.has(focus))
      scenes.set(focus, readFile(sceneURL(focus)))
    return scenes.get(focus)!
  }

  return async (card: Card) => {
    const png = await render(cardMarkup(card), {
      width: cardWidth,
      height: cardHeight,
      fonts,
      images: [{ src: 'scene', data: await scene(card.focus) }],
      // NOTICE: a card has no transparency, and JPEG is about a quarter the size of PNG here,
      // which every deploy uploads once per page. Crawlers accept JPEG everywhere; WebP not yet.
      format: 'jpeg',
      quality: 86,
    })
    return Buffer.from(png)
  }
}
