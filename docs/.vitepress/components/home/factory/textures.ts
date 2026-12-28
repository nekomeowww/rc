/* Textures the scene draws itself: the toon light ramp, soft shadows, and decals. */
import * as THREE from 'three'

/** Three tones of light: the top, the left face, and the right face of a block. */
export function toonGradient(): THREE.DataTexture {
  const tones = [0.2, 0.2, 0.2, 0.3, 0.45, 0.45, 0.75, 1].map(v => Math.round(v * 255))
  const texture = new THREE.DataTexture(new Uint8Array(tones), tones.length, 1, THREE.RedFormat)
  texture.minFilter = THREE.NearestFilter
  texture.magFilter = THREE.NearestFilter
  texture.generateMipmaps = false
  texture.needsUpdate = true
  return texture
}

/** A round blot that fades out from its center, laid under a block as its shadow. */
export function softShadowTexture(): THREE.Texture {
  const canvas = document.createElement('canvas')
  canvas.width = 64
  canvas.height = 64
  const g = canvas.getContext('2d')!
  const gradient = g.createRadialGradient(32, 32, 4, 32, 32, 32)
  gradient.addColorStop(0, 'rgba(0,0,0,1)')
  gradient.addColorStop(0.55, 'rgba(0,0,0,0.6)')
  gradient.addColorStop(1, 'rgba(0,0,0,0)')
  g.fillStyle = gradient
  g.fillRect(0, 0, 64, 64)
  return new THREE.CanvasTexture(canvas)
}

/** A data URL of an Iconify SVG body on a 24 by 24 view box, drawn 256 pixels square in `color`. */
export function svgIconUrl(body: string, color: string): string {
  return `data:image/svg+xml;utf8,${encodeURIComponent(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" width="256" height="256" color="${color}">${body}</svg>`)}`
}

/** A white icon from an Iconify SVG body; it draws once the image has loaded. */
export function iconTexture(body: string): THREE.Texture {
  const canvas = document.createElement('canvas')
  canvas.width = 256
  canvas.height = 256
  const texture = new THREE.CanvasTexture(canvas)
  const image = new Image()
  image.onload = () => {
    canvas.getContext('2d')!.drawImage(image, 0, 0, 256, 256)
    texture.needsUpdate = true
  }
  image.src = svgIconUrl(body, '#fff')
  return texture
}

/**
 * A runtime's logo and name in one ink, like a stencil on a container. The name is drawn at once
 * and again with the logo once the image has loaded.
 */
export function stencilTexture(text: string, ink: string, logo: string): THREE.CanvasTexture {
  const canvas = document.createElement('canvas')
  canvas.width = 512
  canvas.height = 160
  const texture = new THREE.CanvasTexture(canvas)
  texture.colorSpace = THREE.SRGBColorSpace
  texture.anisotropy = 4
  const image = new Image()
  const paint = () => {
    const g = canvas.getContext('2d')!
    g.clearRect(0, 0, canvas.width, canvas.height)
    let x = 8
    if (image.complete && image.naturalWidth > 0) {
      // Flatten the logo to a single ink: draw it, then fill only where it has pixels.
      g.drawImage(image, 8, 16, 128, 128)
      g.globalCompositeOperation = 'source-in'
      g.fillStyle = ink
      g.fillRect(8, 16, 128, 128)
      g.globalCompositeOperation = 'source-over'
      x = 156
    }
    g.fillStyle = ink
    // Shrink the name until it fits beside the logo.
    let fontSize = 84
    const font = (px: number) => `600 ${px}px ui-sans-serif, system-ui, sans-serif`
    g.font = font(fontSize)
    while (g.measureText(text).width > canvas.width - x - 8 && fontSize > 36) {
      fontSize -= 4
      g.font = font(fontSize)
    }
    g.textBaseline = 'middle'
    g.fillText(text, x, 82)
    texture.needsUpdate = true
  }
  image.onload = paint
  image.src = logo
  paint()
  return texture
}
