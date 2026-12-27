export type FileItem = {
  id: string
  parent_id: string
  name: string
  kind: string
  size: number
  phase?: string
  category?: string
  mime_type?: string
  modified_time?: string
  // account_id stamps merged cross-account listings with the account that
  // served the row; single-account views leave it unset.
  account_id?: string
  // account_name rides along on the same merged rows so the UI can say which
  // account a tile came from without a byId lookup; unset on single-account
  // listings.
  account_name?: string
  // Local badges the share browser and 视频收藏夹 draw on a tile: a copy
  // already sits in Pack From Shared, the video is in 视频收藏夹, or the share
  // file was downloaded at least once.
  restored?: boolean
  favorited?: boolean
  downloaded?: boolean
  // share_origin marks a 我的文件 row that is the restored copy of a share
  // file; only such rows expose the manual 已下载 marking.
  share_origin?: boolean
}

export type SortKey = 'name' | 'size' | 'modified'
export type SortDir = 'asc' | 'desc'
export type KindFilter = 'all' | 'folder' | 'file'

// Transfer rows can supply a file name and kind before a drive item exists.
export type FileTypeInfo = Pick<FileItem, 'name' | 'kind'> & Partial<FileItem>

export function isFolder(f: FileTypeInfo): boolean {
  return f.kind === 'drive#folder'
}

// filesQuery builds the listing query for one scope: merged mode walks by
// path segments, single-account mode keeps the 2.0.0 parent_id form. limit
// and page_token are not here — fetchPage appends them, so the parameter set
// per mode stays the 2.0.0 one (parent_id, limit, page_token?, kind?, account).
export function filesQuery(scope: string, segs: string[], folderId: string, kind: KindFilter): string {
  const params = new URLSearchParams()
  if (scope === 'all') {
    params.set('account', 'all')
    for (const seg of segs) params.append('seg', seg)
  } else {
    params.set('parent_id', folderId)
    params.set('account', scope)
  }
  if (kind !== 'all') params.set('kind', kind === 'folder' ? 'drive#folder' : 'drive#file')
  return params.toString()
}

// trashQuery builds the trash listing query for one scope: merged mode asks
// for every account, single-account mode pins the 2.0.0 account param.
// page_token appends only when there is one, so a first page's request keeps
// the 2.0.0 parameter set (account, then the token when paging).
export function trashQuery(scope: string, pageToken: string): string {
  const params = new URLSearchParams({ account: scope })
  if (pageToken) params.set('page_token', pageToken)
  return params.toString()
}

// groupByAccount splits selected rows into per-account id lists so a merged
// view can route each row's mutation to the account that served it; rows
// without a stamp fall under the scope itself (single-account listings).
export function groupByAccount(items: FileItem[], scope: string): Map<string, string[]> {
  const groups = new Map<string, string[]>()
  for (const f of items) {
    const key = f.account_id || scope
    const ids = groups.get(key)
    if (ids) ids.push(f.id)
    else groups.set(key, [f.id])
  }
  return groups
}

// mergeFolderRows folds same-name folder rows into one — the merged view's
// rendering-layer dedup: three accounts each showing a "My Pack" folder read
// as one folder a user can enter (same-path navigation already merges the
// contents inside). Files never fold: same-name files stay one row each,
// told apart by the @account tooltip suffix. A folder group whose rows all
// came from one account keeps that row's stamp and first id, so its inline
// rename/delete keep working (a single-account folder's abilities do not
// regress); a group spanning accounts merges onto the first row stripped of
// its stamp — no single target account, the merged-view guards disable those
// ops. The function is scope-blind: callers apply it only in merged mode.
// Output keeps first-occurrence order; callers re-sort afterwards as usual.
export function mergeFolderRows(items: FileItem[]): FileItem[] {
  const out: FileItem[] = []
  // Output position and accumulated rows of each folder-name group; the
  // first row of a group sits in the output as the merge target.
  const groupAt = new Map<string, number>()
  const rowsOf = new Map<number, FileItem[]>()
  for (const f of items) {
    if (!isFolder(f)) {
      out.push(f)
      continue
    }
    const at = groupAt.get(f.name)
    if (at !== undefined) {
      rowsOf.get(at)!.push(f)
      continue
    }
    groupAt.set(f.name, out.length)
    rowsOf.set(out.length, [f])
    out.push(f)
  }
  for (const [at, rows] of rowsOf) {
    const first = rows[0]
    if (!rows.every((r) => r.account_id === first.account_id)) {
      out[at] = { ...first, account_id: undefined, account_name: undefined }
    }
  }
  return out
}

// sortFiles orders folders first — that is what a file manager user expects
// regardless of the chosen key — then applies the key to both groups.
export function sortFiles(items: FileItem[], key: SortKey, dir: SortDir): FileItem[] {
  const sign = dir === 'asc' ? 1 : -1
  const compare = (a: FileItem, b: FileItem): number => {
    if (isFolder(a) !== isFolder(b)) return isFolder(a) ? -1 : 1
    switch (key) {
      case 'size':
        return sign * (a.size - b.size)
      case 'modified':
        return sign * (timeOf(a) - timeOf(b))
      default:
        return sign * a.name.localeCompare(b.name, 'zh-CN')
    }
  }
  return [...items].sort(compare)
}

function timeOf(f: FileItem): number {
  const t = f.modified_time ? Date.parse(f.modified_time) : NaN
  return Number.isNaN(t) ? 0 : t
}

// filterFiles is the local filter over already loaded pages: PikPak cannot
// search by name, so the UI says so and filters what it has.
export function filterFiles(items: FileItem[], q: string, kind: KindFilter): FileItem[] {
  const needle = q.trim().toLowerCase()
  return items.filter((f) => {
    if (kind === 'folder' && !isFolder(f)) return false
    if (kind === 'file' && isFolder(f)) return false
    if (!needle) return true
    return f.name.toLowerCase().includes(needle)
  })
}

export function formatSize(n: number): string {
  if (!n) return '—'
  const units = ['B', 'K', 'M', 'G', 'T']
  let i = 0
  let v = n
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024
    i++
  }
  return `${v >= 100 || i === 0 ? Math.round(v) : v.toFixed(1)} ${units[i]}`
}

export function isVideo(f: FileTypeInfo): boolean {
  // A folder is a container even when its name ends in a video extension; the
  // icon, the play actions and previewMode must not see it as media.
  if (isFolder(f)) return false
  if (f.category === 'VIDEO') return true
  if ((f.mime_type ?? '').startsWith('video/')) return true
  // Same extension fallback fileKind uses: a row without category/mime still
  // previews and full-plays instead of showing a video icon that does nothing.
  return videoExtensions.includes(extensionOf(f.name))
}

// previewMode says what the share browser may do with one row: a video
// previews and full-plays, an image previews in the overlay only, and every
// other row (folder, archive, document) gets neither action.
export function previewMode(f: FileItem): 'video' | 'image' | null {
  if (isFolder(f)) return null
  if (isVideo(f)) return 'video'
  if (isImage(f)) return 'image'
  return null
}

export type OpenAction = 'folder' | 'video' | 'image' | 'none'

// openAction is the one double-click rule every file list follows for the
// action category: a folder navigates, a video plays, an image previews,
// anything else does nothing. What "play" means depends on where the row
// lives: share rows restore a copy into Pack From Shared and play that, while
// 我的文件 / 回收站 stream the drive file itself (and follow the IINA setting).
export function openAction(f: FileItem): OpenAction {
  if (isFolder(f)) return 'folder'
  return previewMode(f) ?? 'none'
}

export type FileKind = 'folder' | 'video' | 'audio' | 'image' | 'archive' | 'doc' | 'other'

const videoExtensions = ['mkv', 'mp4', 'avi', 'mov', 'wmv', 'flv', 'webm', 'ts', 'm4v', 'mpg', 'mpeg']
const imageExtensions = ['jpg', 'jpeg', 'png', 'gif', 'webp', 'bmp', 'heic', 'heif', 'avif', 'tif', 'tiff', 'svg']
const archiveExtensions = ['zip', 'rar', '7z', 'tar', 'gz', 'bz2', 'xz', 'iso']
const docExtensions = ['pdf', 'txt', 'md', 'doc', 'docx', 'xls', 'xlsx', 'ppt', 'pptx', 'csv', 'epub']

function extensionOf(name: string): string {
  const dot = name.lastIndexOf('.')
  return dot < 0 ? '' : name.slice(dot + 1).toLowerCase()
}

export function isImage(f: FileTypeInfo): boolean {
  if (isFolder(f)) return false
  if (f.category === 'IMAGE') return true
  if ((f.mime_type ?? '').startsWith('image/')) return true
  return imageExtensions.includes(extensionOf(f.name))
}

// fileKind decides which icon a row shows, the way fnOS 文件管理 picks icons:
// the server's category and mime type first, then the extension.
export function fileKind(f: FileTypeInfo): FileKind {
  if (isFolder(f)) return 'folder'
  if (isVideo(f)) return 'video'
  const mime = f.mime_type ?? ''
  if (mime.startsWith('audio/') || f.category === 'AUDIO') return 'audio'
  if (isImage(f)) return 'image'
  const ext = extensionOf(f.name)
  if (videoExtensions.includes(ext)) return 'video'
  if (archiveExtensions.includes(ext)) return 'archive'
  if (docExtensions.includes(ext)) return 'doc'
  return 'other'
}

// thumbPath addresses the server-side thumbnail proxy. A share file needs its
// share id because the bytes come through that share's session; the path has
// no /api prefix so callers can put it after whatever base they use. An
// account id scopes the proxy to that account's drive file.
export function thumbPath(fileID: string, shareID?: string, account?: string): string {
  const params = new URLSearchParams()
  if (shareID) params.set('share_id', shareID)
  params.set('file_id', fileID)
  if (account) params.set('account', account)
  return `thumb?${params.toString()}`
}
