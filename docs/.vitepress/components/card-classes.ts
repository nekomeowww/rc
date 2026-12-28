// @unocss-include: these class lists live outside a component, so UnoCSS must scan this file.
/**
 * UnoCSS classes shared by `Card.vue` and `features/Feature.vue`, which draw the same card:
 * no border, a soft surface a little off the page colour, and on a link card a deeper accent
 * tint with the accent on the title and arrow. The icon, title, and arrow share one row and
 * one vertical centre; the grid stretches cards in a row to one height.
 *
 * Children react to the card's hover through the named group `group/card`, which the card
 * root carries only when it is a link, so an unrelated `group` ancestor never lights it up.
 *
 * NOTICE: UnoCSS extracts classes from source text, so every class here is written out in
 * full; never build one from a template string.
 */

/** Surfaces a card can sit on. */
export type CardSurface = 'soft' | 'panel'

/** Layout of the card root, without its surface colour. */
export const cardRootClasses = [
  'flex',
  'flex-col',
  'gap-2',
  'h-full',
  'pt-4',
  'px-[1.125rem]',
  'pb-[1.125rem]',
  'rounded-[0.875rem]',
  'text-inherit',
  'no-underline',
  // `--rc-outline-transition` animates the hover outline that `theme/rc.css` draws on `.is-link`.
  '[transition:background-color_0.2s_ease,var(--rc-outline-transition)]',
  'motion-reduce:transition-none',
]

/**
 * Surface colours by where the card sits, at rest and on a link card's hover or focus.
 * `soft` is the page; `panel` is a neutral panel (the lanes of `connect/ProtocolGrid.vue`),
 * where the card is a step lighter than the panel in both modes, so the surface alone sets
 * it apart.
 */
export const cardSurfaceClasses: Record<CardSurface, { rest: string[], link: string[] }> = {
  soft: {
    rest: [
      'bg-secondary/85',
      'dark:bg-secondary/55',
    ],
    link: [
      'hover:bg-[hsl(var(--rc-accent)/0.1)]',
      'focus-visible:bg-[hsl(var(--rc-accent)/0.1)]',
      'dark:hover:bg-[hsl(var(--rc-accent)/0.12)]',
      'dark:focus-visible:bg-[hsl(var(--rc-accent)/0.12)]',
    ],
  },
  panel: {
    rest: [
      'bg-background',
      'dark:bg-[hsl(var(--foreground)/0.07)]',
    ],
    link: [
      'hover:bg-[color-mix(in_srgb,hsl(var(--rc-accent))_6%,hsl(var(--background)))]',
      'focus-visible:bg-[color-mix(in_srgb,hsl(var(--rc-accent))_6%,hsl(var(--background)))]',
      'dark:hover:bg-[hsl(var(--rc-accent)/0.14)]',
      'dark:focus-visible:bg-[hsl(var(--rc-accent)/0.14)]',
    ],
  },
}

/**
 * The row of icon, title, and arrow. It is as tall as one title line, and the icon and arrow
 * are centred on that line, so they stay level with the first line when a long title wraps.
 */
export const cardHeadClasses = [
  'flex',
  'items-start',
  'gap-2.5',
]

export function cardTitleClasses(isLink: boolean) {
  return [
    'flex-1',
    'min-w-0',
    'font-semibold',
    'text-[0.96875rem]',
    'leading-[1.375rem]',
    'text-foreground',
    '[transition:color_0.2s_ease]',
    'motion-reduce:transition-none',
    ...isLink
      ? [
          'group-hover/card:text-[hsl(var(--rc-accent-text))]',
          'group-focus-visible/card:text-[hsl(var(--rc-accent-text))]',
        ]
      : [],
  ]
}

/**
 * A short label after the title or the kind. The first badge takes the accent and later
 * ones stay muted; beside the title a badge keeps a gap from the text.
 */
export function cardBadgeClasses(index: number, inTitle: boolean) {
  return [
    'inline-block',
    'px-[0.4375rem]',
    'rounded-full',
    'text-[0.6875rem]',
    'font-semibold',
    'leading-5',
    'align-[0.0625rem]',
    inTitle ? 'ml-1.5' : '',
    ...index === 0
      ? [
          'bg-[hsl(var(--rc-accent)/0.12)]',
          'text-[hsl(var(--rc-accent-text))]',
        ]
      : [
          'bg-muted',
          'text-muted-foreground',
        ],
  ]
}

export function cardArrowClasses(isExternal: boolean) {
  return [
    isExternal ? 'i-lucide-arrow-up-right' : 'i-lucide-arrow-right',
    'flex-none',
    'mt-[0.1875rem]',
    'text-[1rem]',
    'text-muted-foreground/70',
    '[transition:transform_0.2s_ease,color_0.2s_ease]',
    'motion-reduce:transition-none',
    'group-hover/card:text-[hsl(var(--rc-accent-text))]',
    'group-focus-visible/card:text-[hsl(var(--rc-accent-text))]',
    'motion-safe:group-hover/card:translate-x-[3px]',
    'motion-safe:group-focus-visible/card:translate-x-[3px]',
  ]
}

/** The muted kind label under the title, with the badges beside it. */
export const cardKindClasses = [
  'flex',
  'flex-wrap',
  'items-center',
  'gap-x-1.5',
  'gap-y-1',
  'text-[0.78125rem]',
  'leading-[1.3]',
  'text-muted-foreground',
]

/**
 * Links inside the slotted Markdown of `prerequisites/Prerequisite.vue`: the
 * foreground colour with a soft accent underline, turning to the accent on hover.
 */
export const slottedLinkClasses = [
  '[&_a]:text-foreground',
  '[&_a]:font-medium',
  '[&_a]:underline',
  '[&_a]:decoration-[hsl(var(--rc-accent)/0.4)]',
  '[&_a]:underline-offset-[3px]',
  '[&_a]:[transition:color_0.2s_ease,text-decoration-color_0.2s_ease]',
  'motion-reduce:[&_a]:transition-none',
  '[&_a:hover]:text-[hsl(var(--rc-accent-text))]',
  '[&_a:hover]:decoration-current',
]
