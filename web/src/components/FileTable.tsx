import type { MouseEvent, ReactNode } from 'react'
import { dateText } from '../dates'
import { formatSize, isFolder, type FileItem } from '../files'
import { getLang, makeT } from '../i18n'
import { FileIcon } from './icons'
import { useFileHoverCard, type HoverInfo } from './FileHoverCard'

type Props = {
  items: FileItem[]
  selected?: Set<string>
  onSelect?: (index: number, e: MouseEvent) => void
  onOpen?: (f: FileItem) => void
  onMenu?: (e: MouseEvent, f: FileItem) => void
  onDragStart?: (f: FileItem) => void
  onDropOn?: (folderId: string) => void
  // badge puts the local status before the icon, where a list keeps the eye.
  badge?: (f: FileItem) => { icon: ReactNode; title: string; kind: 'restored' | 'star' | 'downloaded' } | null
  // accountOf names the account a merged row came from, shown as muted small
  // text on the name row. Merged pages pass it; single-account views omit it.
  accountOf?: (f: FileItem) => string
  // pathOf and shareOf add a 位置 and a 分享 column after the name when the
  // caller supplies them; the search results page does, other views do not.
  pathOf?: (f: FileItem) => string
  shareOf?: (f: FileItem) => string
  // thumbSrc feeds the hover card only — the list itself draws no thumbnail.
  // hoverInfo adds the account, share or path context the card may show.
  thumbSrc?: (f: FileItem) => string
  hoverInfo?: (f: FileItem) => HoverInfo | undefined
}

// FileTable renders the list view with the Finder's selection: a row is
// selected by clicking it, there are no checkboxes. Every interaction is
// optional, so a page such as 回收站 can show the same table read-only or
// with its own actions.
export default function FileTable({ items, selected, onSelect, onOpen, onMenu, onDragStart, onDropOn, badge, accountOf, pathOf, shareOf, thumbSrc, hoverInfo }: Props) {
  const t = makeT(getLang())
  const hover = useFileHoverCard()
  return (
    <>
    <table className={pathOf ? 'file-table search-results' : 'file-table file-list'}>
      <thead>
        <tr>
          <th className="col-status" />
          <th className="col-name">{t('files.th_name')}</th>
          {pathOf && <th className="col-path">{t('files.th_path')}</th>}
          {shareOf && <th>{t('files.th_share')}</th>}
          <th className="col-size">{t('files.th_size')}</th>
          <th className="col-time">{t('files.th_modified')}</th>
        </tr>
      </thead>
      <tbody>
        {items.map((f, index) => {
          const isSelected = selected?.has(f.id) ?? false
          const mark = badge?.(f)
          const account = accountOf?.(f)
          const path = pathOf?.(f)
          return (
            <tr
              key={f.id}
              data-file-id={f.id}
              aria-selected={isSelected}
              className={isSelected ? 'selected' : ''}
              draggable={Boolean(onDragStart)}
              onDragStart={() => onDragStart?.(f)}
              onDragOver={(e) => {
                if (onDropOn && isFolder(f)) e.preventDefault()
              }}
              onDrop={(e) => {
                if (!onDropOn || !isFolder(f)) return
                e.preventDefault()
                onDropOn(f.id)
              }}
              onClick={(e) => onSelect?.(index, e)}
              onDoubleClick={() => onOpen?.(f)}
              onContextMenu={(e) => onMenu?.(e, f)}
              onPointerEnter={(e) =>
                hover.enter(e, f, {
                  layout: 'list',
                  thumb: isFolder(f) ? undefined : thumbSrc?.(f),
                  ...(hoverInfo?.(f) ?? {}),
                })
              }
              onPointerLeave={hover.leave}
            >
              <td className="col-status">
                {mark && (
                  <span className={`list-badge ${mark.kind}`} title={mark.title} aria-label={mark.title}>
                    {mark.icon}
                  </span>
                )}
              </td>
              <td className="col-name">
                <span className="name-cell">
                  <span className="file-icon">
                    <FileIcon file={f} />
                  </span>
                  {/* No native title here: the hover card already carries the
                      full name (and @account), and a browser tooltip would
                      paint over that card at the pointer. */}
                  <span className="name-text">{f.name}</span>
                  {account && <span className="file-account">{account}</span>}
                </span>
              </td>
              {pathOf && (
                <td className="col-path muted small">
                  <span className="path-text" title={path}>
                    {path}
                  </span>
                </td>
              )}
              {shareOf && <td className="muted small">{shareOf(f)}</td>}
              <td className="col-size muted">{isFolder(f) ? '—' : formatSize(f.size)}</td>
              <td className="col-time muted">{dateText(f.modified_time)}</td>
            </tr>
          )
        })}
      </tbody>
    </table>
    {hover.card}
    </>
  )
}
