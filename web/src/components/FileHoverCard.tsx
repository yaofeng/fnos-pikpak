import { useCallback, useEffect, useRef, useState, type PointerEvent, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { dateText } from '../dates'
import { formatSize, isFolder, type FileItem } from '../files'
import { fileTypeKey, hoverCardPosition, type HoverAnchor } from '../hoverCard'
import { getLang, makeT } from '../i18n'
import { FileIcon } from './icons'

// HoverInfo is the caller-supplied context beyond the row itself: the account
// that served a merged row, the share a share file came from, and the path a
// search hit lives at. HoverCardInfo adds the thumbnail URL the card shows.
export type HoverInfo = { account?: string; share?: string; path?: string }
export type HoverCardInfo = HoverInfo & { thumb?: string }

// FILE_HOVER_DELAY keeps the card from flashing while the pointer crosses a
// list; the same delay is the spec's ≈350ms.
export const FILE_HOVER_DELAY = 350

// thumbStates remembers each thumbnail URL's outcome for this session: a URL
// that failed is not retried, and one that already loaded paints immediately
// instead of flashing the fallback icon.
const thumbStates = new Map<string, 'ready' | 'failed'>()

// FileHoverCard is the shared information card: a 16:10 thumbnail on the left,
// the file's name, type, size and modified time on the right, plus account,
// share or relative path when the caller has them. It carries information
// only — pointer-events stay off — so it never intercepts the row's own
// click, double-click, right-click or drag.
export default function FileHoverCard({
  file,
  info,
  position,
}: {
  file: FileItem
  info?: HoverCardInfo
  position: { left: number; top: number }
}) {
  const t = makeT(getLang())
  const folder = isFolder(file)
  const thumb = folder ? undefined : info?.thumb
  const known = thumb ? thumbStates.get(thumb) : undefined
  const [loaded, setLoaded] = useState(known === 'ready')
  const [failed, setFailed] = useState(known === 'failed')
  const showThumb = Boolean(thumb) && !failed

  return (
    <div
      className="file-hover-card"
      role="tooltip"
      style={{ left: position.left, top: position.top }}
    >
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
      <div className="file-hover-card-body">
        <div className="file-hover-card-name" title={file.name}>
          {file.name}
        </div>
        <div className="file-hover-card-line">{t(fileTypeKey(file))}</div>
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

type HoverState = { file: FileItem; info?: HoverCardInfo; anchor: HoverAnchor }

function rectOf(el: Element): HoverAnchor {
  const r = el.getBoundingClientRect()
  return { left: r.left, top: r.top, right: r.right, bottom: r.bottom, width: r.width, height: r.height }
}

// useFileHoverCard owns one hover card for a list. A row calls enter on
// pointerenter; touch pointers are ignored (a tap must not leave a sticky
// card), and a 350ms timer arms the card. Scrolling, starting a drag, opening
// a context menu, double-clicking or the window losing focus hides it at
// once, because those are exactly the moments the card must not stand in the
// way. The card is portalled to <body> and positioned in viewport
// coordinates.
export function useFileHoverCard(): {
  enter(e: PointerEvent<HTMLElement>, f: FileItem, info?: HoverCardInfo): void
  leave(): void
  card: ReactNode
} {
  const [state, setState] = useState<HoverState | null>(null)
  const timer = useRef<number | null>(null)

  const clearTimer = useCallback(() => {
    if (timer.current !== null) {
      window.clearTimeout(timer.current)
      timer.current = null
    }
  }, [])

  const leave = useCallback(() => {
    clearTimer()
    setState(null)
  }, [clearTimer])

  const enter = useCallback(
    (e: PointerEvent<HTMLElement>, f: FileItem, info?: HoverCardInfo) => {
      // Touch never arms the card, and a held pointer button means the user
      // is marquee-selecting or dragging — the card must not appear mid-drag.
      if (e.pointerType === 'touch' || e.buttons !== 0) return
      clearTimer()
      const el = e.currentTarget
      timer.current = window.setTimeout(() => {
        timer.current = null
        if (!el.isConnected) return
        setState({ file: f, info, anchor: rectOf(el) })
      }, FILE_HOVER_DELAY)
    },
    [clearTimer],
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

  const card =
    state && typeof document !== 'undefined'
      ? createPortal(
          <FileHoverCard
            key={state.file.id}
            file={state.file}
            info={state.info}
            position={hoverCardPosition(
              state.anchor,
              { width: window.innerWidth, height: window.innerHeight },
              { width: 320, height: 140 },
            )}
          />,
          document.body,
        )
      : null

  return { enter, leave, card }
}