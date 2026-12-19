import { useState, type MouseEvent, type ReactNode } from 'react'
import { formatSize, isFolder, isVideo, type FileItem } from '../files'
import { CheckIcon, FileIcon, PlayIcon } from './icons'
import { useFileHoverCard, type HoverInfo } from './FileHoverCard'

type Props = {
  items: FileItem[]
  selected: Set<string>
  onSelect: (index: number, e: MouseEvent) => void
  onOpen: (f: FileItem) => void
  onMenu: (e: MouseEvent, f: FileItem) => void
  // Omitting onDragStart also drops the draggable attribute, the way
  // FileTable treats it: a read-only page passes neither.
  onDragStart?: (f: FileItem) => void
  // onDragEnd fires on the source element however the drag ended, including a
  // drop on empty space; the page uses it to dismiss its drag overlay.
  onDragEnd?: () => void
  onDropOn: (folderId: string) => void
  // thumbSrc maps a file to a thumbnail URL. A tile falls back to its icon
  // when the request fails (no thumbnail, expired link, offline).
  thumbSrc?: (f: FileItem) => string
  // badge draws a local status in the tile's top-right corner: a check for
  // 已转存, a star for a video in 视频收藏夹. The caller decides which one wins.
  badge?: (f: FileItem) => { icon: ReactNode; title: string; kind: 'restored' | 'star' | 'downloaded' } | null
  // accountOf names the account a merged row came from, shown as muted small
  // text under the tile name. Merged pages pass it; single-account views omit.
  accountOf?: (f: FileItem) => string
  // hoverInfo adds the account, share or path context the hover card shows.
  hoverInfo?: (f: FileItem) => HoverInfo | undefined
}

// FileGrid is the icon view of the Finder: no card around each item, the name
// highlighted when selected, and a single click selecting instead of a
// checkbox.
export default function FileGrid({ items, selected, onSelect, onOpen, onMenu, onDragStart, onDragEnd, onDropOn, thumbSrc, badge, accountOf, hoverInfo }: Props) {
  const [failed, setFailed] = useState<Set<string>>(() => new Set())
  const hover = useFileHoverCard()
  return (
    <>
    <div className="file-grid" role="listbox" aria-multiselectable="true">
      {items.map((f, index) => {
        const mark = badge?.(f)
        const account = accountOf?.(f)
        return (
        <div
          key={f.id}
          data-file-id={f.id}
          role="option"
          aria-selected={selected.has(f.id)}
          className={selected.has(f.id) ? 'tile selected' : 'tile'}
          draggable={Boolean(onDragStart)}
          onDragStart={() => onDragStart?.(f)}
          onDragEnd={onDragEnd}
          onDragOver={(e) => {
            if (isFolder(f)) e.preventDefault()
          }}
          onDrop={(e) => {
            if (!isFolder(f)) return
            e.preventDefault()
            onDropOn(f.id)
          }}
          onClick={(e) => onSelect(index, e)}
          onDoubleClick={() => onOpen(f)}
          onContextMenu={(e) => onMenu(e, f)}
          onPointerEnter={(e) =>
            // The icon view's card is text-only: no thumbnail is handed over.
            hover.enter(e, f, {
              layout: 'grid',
              ...(hoverInfo?.(f) ?? {}),
            })
          }
          onPointerLeave={hover.leave}
        >
          <div className="tile-icon">
            {thumbSrc && !isFolder(f) && !failed.has(f.id) ? (
              <img
                className="tile-thumb"
                src={thumbSrc(f)}
                alt=""
                loading="lazy"
                decoding="async"
                onError={() =>
                  setFailed((prev) => {
                    const next = new Set(prev)
                    next.add(f.id)
                    return next
                  })
                }
              />
            ) : (
              <FileIcon file={f} size={56} />
            )}
            {selected.has(f.id) && <span className="tile-check"><CheckIcon size={14} /></span>}
            {isVideo(f) && <span className="tile-video"><PlayIcon size={13} /></span>}
            {mark && (
              <span className={`tile-badge ${mark.kind}`} title={mark.title} aria-label={mark.title}>
                {mark.icon}
              </span>
            )}
            {!isFolder(f) && <span className="tile-size">{formatSize(f.size)}</span>}
          </div>
          <div className="tile-label">
            {/* The hover card carries the full name and account, so the tile
                name stays free of a native title tooltip that would cover it. */}
            <span className="tile-name">{f.name}</span>
            {account && <span className="file-account">{account}</span>}
          </div>
        </div>
        )
      })}
    </div>
    {hover.card}
    </>
  )
}
