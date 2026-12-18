import { useCallback, useEffect, useLayoutEffect, useRef, useState, type PointerEvent, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { dateText } from '../dates'
import { formatSize, isFolder, type FileItem } from '../files'
import {
  HOVER_CARD_GRID_WIDTH,
  HOVER_CARD_HEIGHT,
  HOVER_CARD_LIST_WIDTH,
  HOVER_CARD_MARGIN,
  hoverCardPosition,
  pointerHoverCardPosition,
  type HoverAnchor,
  type HoverPoint,
} from '../hoverCard'
import { getLang, makeT } from '../i18n'
import { FileIcon } from './icons'

// HoverInfo is the caller-supplied context beyond the row itself: the account
// that served a merged row, the share a share file came from, and the path a
// search hit lives at. HoverCardInfo adds the thumbnail URL the card shows and
// the layout it overlays: a list card shows the thumbnail and anchors to the
// pointer, an icon-grid card is text-only and anchors to the tile.
export type HoverInfo = { account?: string; share?: string; path?: string }
export type HoverCardInfo = HoverInfo & { thumb?: string; layout?: 'list' | 'grid' }

// FILE_HOVER_DELAY keeps the card from flashing while the pointer crosses a
// list; the same delay is the spec's ≈350ms.
export const FILE_HOVER_DELAY = 350

// thumbStates remembers each thumbnail URL's outcome for this session: a URL
// that failed is not retried, and one that already loaded paints immediately
// instead of flashing the fallback icon.
const thumbStates = new Map<string, 'ready' | 'failed'>()

// SSR has no layout to measure, so the static render keeps plain useEffect.
const useIsomorphicLayoutEffect = typeof window === 'undefined' ? useEffect : useLayoutEffect

// FileHoverCard is the shared information card. In the list view it shows a
// 16:10 thumbnail on the left and the text column on the right; in the icon
// view it shows the text column only. The text column keeps a two-line title
// minimum so short names never shrink the card, while a long name wraps in
// full because the card replaces the native title tooltip. It carries the
// size, modified time and any account, share or path the caller supplied. It
// is information only — pointer-events stay off — so it never intercepts the
// row's own click, double-click, right-click or drag.
export default function FileHoverCard({
  file,
  info,
  position,
  onMeasure,
}: {
  file: FileItem
  info?: HoverCardInfo
  position: { left: number; top: number }
  // onMeasure hands the rendered border-box height back to the owner so a
  // card grown by a long wrapped title can still fold and clamp inside the
  // viewport.
  onMeasure?: (height: number) => void
}) {
  const t = makeT(getLang())
  const layout = info?.layout ?? 'list'
  const folder = isFolder(file)
  const thumb = folder ? undefined : info?.thumb
  const known = thumb ? thumbStates.get(thumb) : undefined
  const [loaded, setLoaded] = useState(known === 'ready')
  const [failed, setFailed] = useState(known === 'failed')
  const showThumb = layout === 'list' && Boolean(thumb) && !failed
  const cardRef = useRef<HTMLDivElement>(null)

  // Runs before paint in the browser, so the card never flashes at a position
  // computed for the initial height estimate.
  useIsomorphicLayoutEffect(() => {
    const el = cardRef.current
    if (el && onMeasure) onMeasure(Math.ceil(el.getBoundingClientRect().height))
  }, [onMeasure, file.name, layout, info?.account, info?.share, info?.path])

  return (
    <div
      ref={cardRef}
      className={layout === 'list' ? 'file-hover-card' : 'file-hover-card text-only'}
      role="tooltip"
      style={{ left: position.left, top: position.top }}
    >
      {layout === 'list' && (
        <div className="file-hover-card-thumb">
          {/* The icon sits underneath the picture: it paints first, and a
              loaded thumbnail fades in over it, so a missing or broken image
              never leaves a blank box or shifts the layout. */}
          <span className="file-hover-card-fallback" aria-hidden="true">
            <FileIcon file={file} size={44} />
          </span>
          {showThumb && (
            <img
              className={loaded ? 'file-hover-card-img ready' : 'file-hover-card-img'}
              src={thumb}
              alt=""
              loading="lazy"
              decoding="async"
              onLoad={() => {
                if (thumb) thumbStates.set(thumb, 'ready')
                setLoaded(true)
              }}
              onError={() => {
                if (thumb) thumbStates.set(thumb, 'failed')
                setFailed(true)
              }}
            />
          )}
        </div>
      )}
      <div className="file-hover-card-body">
        <div className="file-hover-card-name">
          <span className="file-hover-card-name-text">{file.name}</span>
        </div>
        <div className="file-hover-card-line">
          {t('files.th_size')} {folder ? '—' : formatSize(file.size)}
        </div>
        <div className="file-hover-card-line">
          {t('files.th_modified')} {dateText(file.modified_time)}
        </div>
        {info?.account && (
          <div className="file-hover-card-line">
            {t('hover.account')} {info.account}
          </div>
        )}
        {info?.share && (
          <div className="file-hover-card-line">
            {t('files.th_share')} {info.share}
          </div>
        )}
        {info?.path && (
          <div className="file-hover-card-line">
            {t('files.th_path')} {info.path}
          </div>
        )}
      </div>
    </div>
  )
}

type HoverAnchorSpec =
  | { kind: 'rect'; rect: HoverAnchor }
  | { kind: 'pointer'; point: HoverPoint }
type HoverState = { file: FileItem; info?: HoverCardInfo; anchor: HoverAnchorSpec }

function rectOf(el: Element): HoverAnchor {
  const r = el.getBoundingClientRect()
  return { left: r.left, top: r.top, right: r.right, bottom: r.bottom, width: r.width, height: r.height }
}

// useFileHoverCard owns one hover card for a list. A row calls enter on
// pointerenter; touch pointers are ignored (a tap must not leave a sticky
// card), and a 350ms timer arms the card. A list card tracks the pointer while
// the timer runs and opens with its top-left corner on the pointer's current
// position; an icon-grid card anchors to the tile's rect. Scrolling, starting
// a drag, opening a context menu, double-clicking or the window losing focus
// hides the card or cancels its timer at once, because those are exactly the
// moments the card must not stand in the way. Its measured height feeds the
// placement, so a long wrapped title still opens fully inside the viewport.
// The card is portalled to <body> and positioned in viewport coordinates.
export function useFileHoverCard(): {
  enter(e: PointerEvent<HTMLElement>, f: FileItem, info?: HoverCardInfo): void
  leave(): void
  card: ReactNode
} {
  const [state, setState] = useState<HoverState | null>(null)
  // The card's measured border-box height for the current file; until it is
  // measured the initial estimate is used, then a wrapped long title's true
  // height drives the viewport fold/clamp.
  const [measured, setMeasured] = useState<{ id: string; height: number } | null>(null)
  const timer = useRef<number | null>(null)
  const pendingPoint = useRef<HoverPoint | null>(null)

  const trackPointer = useCallback((e: globalThis.PointerEvent) => {
    pendingPoint.current = { x: e.clientX, y: e.clientY }
  }, [])

  const clearTimer = useCallback(() => {
    if (timer.current !== null) {
      window.clearTimeout(timer.current)
      timer.current = null
    }
    window.removeEventListener('pointermove', trackPointer, true)
  }, [trackPointer])

  const leave = useCallback(() => {
    clearTimer()
    setMeasured(null)
    setState(null)
  }, [clearTimer])

  const enter = useCallback(
    (e: PointerEvent<HTMLElement>, f: FileItem, info?: HoverCardInfo) => {
      // Touch never arms the card, and a held pointer button means the user
      // is marquee-selecting or dragging — the card must not appear mid-drag.
      if (e.pointerType === 'touch' || e.buttons !== 0) return
      clearTimer()
      const el = e.currentTarget
      if ((info?.layout ?? 'list') === 'grid') {
        timer.current = window.setTimeout(() => {
          timer.current = null
          if (!el.isConnected) return
          setMeasured(null)
          setState({ file: f, info, anchor: { kind: 'rect', rect: rectOf(el) } })
        }, FILE_HOVER_DELAY)
        return
      }
      // The card appears a beat after the pointer entered; track it so the
      // card's top-left lands on where the pointer actually is at show time.
      pendingPoint.current = { x: e.clientX, y: e.clientY }
      window.addEventListener('pointermove', trackPointer, true)
      timer.current = window.setTimeout(() => {
        timer.current = null
        window.removeEventListener('pointermove', trackPointer, true)
        if (!el.isConnected) return
        setMeasured(null)
        setState({
          file: f,
          info,
          anchor: { kind: 'pointer', point: pendingPoint.current ?? { x: e.clientX, y: e.clientY } },
        })
      }, FILE_HOVER_DELAY)
    },
    [clearTimer, trackPointer],
  )

  // Any of these cancels a pending timer and drops a visible card: a card must
  // never paint over a just-opened context menu, outlive a double-click into
  // the viewer, or linger through a scroll or drag.
  useEffect(() => {
    const hide = () => leave()
    window.addEventListener('scroll', hide, true)
    window.addEventListener('dragstart', hide, true)
    window.addEventListener('contextmenu', hide, true)
    window.addEventListener('dblclick', hide, true)
    window.addEventListener('blur', hide)
    return () => {
      window.removeEventListener('scroll', hide, true)
      window.removeEventListener('dragstart', hide, true)
      window.removeEventListener('contextmenu', hide, true)
      window.removeEventListener('dblclick', hide, true)
      window.removeEventListener('blur', hide)
    }
  }, [leave])

  // Unmounting the list drops any pending timer.
  useEffect(() => clearTimer, [clearTimer])

  const activeID = state?.file.id ?? ''
  const onMeasure = useCallback(
    (height: number) => {
      setMeasured((prev) => (prev && prev.id === activeID && prev.height === height ? prev : { id: activeID, height }))
    },
    [activeID],
  )

  let card: ReactNode = null
  if (state && typeof document !== 'undefined') {
    const viewport = { width: window.innerWidth, height: window.innerHeight }
    const layout = state.info?.layout ?? 'list'
    const width = Math.min(
      layout === 'grid' ? HOVER_CARD_GRID_WIDTH : HOVER_CARD_LIST_WIDTH,
      viewport.width - 2 * HOVER_CARD_MARGIN,
    )
    const height = measured && measured.id === state.file.id ? measured.height : HOVER_CARD_HEIGHT
    const box = { width, height }
    const position =
      state.anchor.kind === 'pointer'
        ? pointerHoverCardPosition(state.anchor.point, viewport, box)
        : hoverCardPosition(state.anchor.rect, viewport, box)
    card = createPortal(
      <FileHoverCard
        key={state.file.id}
        file={state.file}
        info={state.info}
        position={position}
        onMeasure={onMeasure}
      />,
      document.body,
    )
  }

  return { enter, leave, card }
}
