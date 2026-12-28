// The part of `subset-font` that `cjk-font.ts` calls. The package ships no types.
// Reference: the "Options" section of the subset-font 2.10.0 README, https://www.npmjs.com/package/subset-font/v/2.10.0
declare module 'subset-font' {
  interface SubsetFontOptions {
    /** `'truetype'` is an alias of `'sfnt'`. */
    targetFormat?: 'sfnt' | 'woff' | 'woff2' | 'truetype'
    preserveNameIds?: number[]
    variationAxes?: Record<string, number | { min: number, max: number, default?: number }>
    keepAllGlyphs?: boolean
  }

  export default function subsetFont(font: Uint8Array, text: string, options?: SubsetFontOptions): Promise<Uint8Array>
}
