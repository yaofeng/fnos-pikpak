// Geometry for the shared hover card. A list anchors the card's top-left to
// the pointer; an icon grid keeps card beside the tile's rect, vertically
// centred. Both fold back when the card would overflow and are clamped into
// the viewport on both axes so a narrow screen never scrolls sideways.
export type HoverAnchor = { left: number; top: number; right: number; bottom: number; width: number; height: number }
export type HoverPoint = { x: number; y: number }
export type HoverCardBox = { width: number; height: number }
export type Viewport = { width: number; height: number }

export const HOVER_CARD_MARGIN = 8
export const HOVER_CARD_GAP = 12
// The rendered card's border-box widths, kept in sync with index.css: a list
// card carries a 160px thumbnail plus a 256px text column, the text-only icon
// card is just that column. HOVER_CARD_HEIGHT is the initial estimate used
// before the card is measured; a long filename wraps and the measured height
// replaces it so the card still folds and clamps inside the viewport.
export const HOVER_CARD_LIST_WIDTH = 450
export const HOVER_CARD_GRID_WIDTH = 278
export const HOVER_CARD_HEIGHT = 170

export function hoverCardPosition(
  anchor: HoverAnchor,
  viewport: Viewport,
  card: HoverCardBox,
  gap: number = HOVER_CARD_GAP,
  margin: number = HOVER_CARD_MARGIN,
): { left: number; top: number } {
  let left = anchor.right + gap
  if (left + card.width > viewport.width - margin) left = anchor.left - gap - card.width
  const maxLeft = Math.max(margin, viewport.width - card.width - margin)
  left = Math.min(Math.max(left, margin), maxLeft)

  let top = anchor.top + anchor.height / 2 - card.height / 2
  const maxTop = Math.max(margin, viewport.height - card.height - margin)
  top = Math.min(Math.max(top, margin), maxTop)
  return { left, top }
}

// pointerHoverCardPosition puts the card's top-left corner on the pointer.
// When the card would leave the viewport on the right or bottom it folds to
// the other side of the pointer; the final clamp keeps the safe margin even
// when the card itself is wider or taller than the viewport.
export function pointerHoverCardPosition(
  point: HoverPoint,
  viewport: Viewport,
  card: HoverCardBox,
  margin: number = HOVER_CARD_MARGIN,
): { left: number; top: number } {
  let left = point.x
  if (left + card.width > viewport.width - margin) left = point.x - card.width
  const maxLeft = Math.max(margin, viewport.width - card.width - margin)
  left = Math.min(Math.max(left, margin), maxLeft)

  let top = point.y
  if (top + card.height > viewport.height - margin) top = point.y - card.height
  const maxTop = Math.max(margin, viewport.height - card.height - margin)
  top = Math.min(Math.max(top, margin), maxTop)
  return { left, top }
}