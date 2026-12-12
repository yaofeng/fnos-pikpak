import { formatSize, isFolder, type FileItem } from './files'
import { getLang, makeT, type Lang } from './i18n'

// ShareDirPage is one /api/share/files page. total is the directory's cached
// row count; next_page_token walks the same snapshot; truncated says the cached
// snapshot itself is still filling (not merely that another page exists).
// stale says the snapshot is past its calibration window or incomplete;
// error_kind names a failed refresh that left the previous rows in place;
// refreshing says a directory task is queued or running now, which is the only
// case the browser polls.
export type ShareDirPage = {
  items: FileItem[]
  next_page_token: string
  total?: number
  truncated?: boolean
  stale?: boolean
  fetched_at?: string
  checked_at?: string
  error_kind?: string
  generation?: number
  refreshing?: boolean
}

// onlyFolderEntry returns the folder a share browser should enter without
// showing the root, when the root holds exactly one entry and that entry is a
// folder: there is nothing to choose, so the extra level is pure navigation.
// The server's total must be one too, and a cursor means another page exists:
// either case would hide entries with no way back.
export function onlyFolderEntry(items: FileItem[], nextPageToken: string, total: number): FileItem | null {
  if (nextPageToken) return null
  if (total !== 1) return null
  if (items.length !== 1) return null
  return isFolder(items[0]) ? items[0] : null
}

// appendSharePage appends a later page to the rows already on screen. A row
// id already shown is dropped: a repeated click or a retried request must not
// duplicate a row.
export function appendSharePage(current: FileItem[], page: FileItem[]): FileItem[] {
  const seen = new Set(current.map((f) => f.id))
  return [...current, ...page.filter((f) => !seen.has(f.id))]
}

type ShareBadgeKind = 'downloaded' | 'star' | 'restored'

// shareBadgeKind picks the one badge a share listing shows on a video. 已下载
// wins over 已收藏 and 已转存: it is the fact the user asked to see, and only
// one badge is drawn per tile.
export function shareBadgeKind(downloaded: boolean, favorited: boolean, restored: boolean): ShareBadgeKind | null {
  if (downloaded) return 'downloaded'
  if (favorited) return 'star'
  if (restored) return 'restored'
  return null
}

// 分享收藏夹 reads the totals the server remembered; it never asks for a
// count itself. A share visited for the first time (or after a day) has none
// yet, and shows a dash until the next look at the list.
type ShareTotals = { file_count: number; total_size: number; stats_checked: boolean }

export function favoriteCountText(fav: ShareTotals): string {
  return fav.file_count >= 0 ? fav.file_count.toLocaleString() : '—'
}

export function favoriteSizeText(fav: ShareTotals): string {
  if (fav.total_size > 0) return formatSize(fav.total_size)
  // A counted share with nothing in it is 0 B; an uncounted one is unknown.
  return fav.file_count === 0 ? '0 B' : '—'
}

export function favoriteStatsHint(fav: ShareTotals, lang?: Lang): string {
  if (fav.file_count >= 0) return ''
  const t = makeT(lang ?? getLang())
  return fav.stats_checked ? t('shares.stats_unavailable') : t('shares.stats_pending')
}

// 分享收藏夹 sorts the cached list in the browser: there is nothing to ask
// the server for. 'default' keeps the order the list arrived in.
export type FavoriteSortKey = 'default' | 'name' | 'owner' | 'count' | 'size' | 'shared' | 'expire'
export type FavoriteSortDir = 'asc' | 'desc'

type FavoriteSortable = {
  display_title: string
  title: string
  share_id: string
  owner_name: string
  file_count: number
  total_size: number
  share_created_at: string
  expire_at: number
}

type SortValue = { v: number | string; unknown?: boolean }

function sortValue(fav: FavoriteSortable, key: Exclude<FavoriteSortKey, 'default'>): SortValue {
  switch (key) {
    case 'name':
      return { v: fav.display_title || fav.title || fav.share_id }
    case 'owner':
      return { v: fav.owner_name, unknown: fav.owner_name === '' }
    case 'count':
      return { v: fav.file_count, unknown: fav.file_count < 0 }
    case 'size':
      return { v: fav.total_size, unknown: fav.total_size < 0 }
    case 'shared': {
      const at = Date.parse(fav.share_created_at)
      return { v: Number.isNaN(at) ? 0 : at, unknown: Number.isNaN(at) }
    }
    case 'expire':
      // -1 is PikPak's "never expires": the farthest date, not an unknown.
      return fav.expire_at === -1
        ? { v: Number.MAX_SAFE_INTEGER }
        : { v: fav.expire_at, unknown: fav.expire_at === 0 }
  }
}

export function sortShareFavorites<T extends FavoriteSortable>(
  items: T[],
  key: FavoriteSortKey,
  dir: FavoriteSortDir,
): T[] {
  if (key === 'default') return items.slice()
  const sign = dir === 'asc' ? 1 : -1
  return items.slice().sort((a, b) => {
    const x = sortValue(a, key)
    const y = sortValue(b, key)
    // A missing total, creator or date sinks to the bottom either way; it is
    // not a small value that flips to the top when the order reverses.
    if (x.unknown || y.unknown) {
      if (x.unknown && y.unknown) return 0
      return x.unknown ? 1 : -1
    }
    if (typeof x.v === 'number' && typeof y.v === 'number') return (x.v - y.v) * sign
    return String(x.v).localeCompare(String(y.v), 'zh') * sign
  })
}
