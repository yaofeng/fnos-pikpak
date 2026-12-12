import { fileKind, type FileItem, type FileKind } from './files'

// Geometry for the shared hover card: the card prefers the row's right side,
// flips left when it would overflow, and is clamped into the viewport on both
// axes so a narrow screen never scrolls sideways.
export type HoverAnchor = { left: number; top: number; right: number; bottom: number; width: number; height: number }
export type HoverCardBox = { width: number; height: number }
export type Viewport = { width: number; height: number }

export const HOVER_CARD_MARGIN = 8
export const HOVER_CARD_GAP = 12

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

const typeKeys: Record<FileKind, string> = {
  folder: 'hover.type_folder',
  video: 'hover.type_video',
  image: 'hover.type_image',
  audio: 'hover.type_audio',
  archive: 'hover.type_archive',
  doc: 'hover.type_doc',
  other: 'hover.type_other',
}

// fileTypeKey names the type line the card shows, in the reader's language.
export function fileTypeKey(f: FileItem): string {
  return typeKeys[fileKind(f)]
}