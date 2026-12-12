import { apiPost, ApiError } from './api'
import { getLang, makeT, type Lang } from './i18n'

// DownloadItem is one queued file: which drive file, and under which bound
// account. An empty account_id falls back to the request's ?account= (and
// then to the default account), which is what share and favorites callers send.
// The optional share_* fields carry the file's share identity so a successful
// download can record history and the copy relation.
export type DownloadItem = {
  file_id: string
  account_id: string
  share_id?: string
  share_file_id?: string
  share_name?: string
  share_owner?: string
}

// DownloadMarkItem addresses a file either by its share identity or by the
// drive id of its restored copy (the server resolves the copy to its share
// identity through the relation table).
export type DownloadMarkItem =
  | { share_id: string; file_id: string; name: string; owner: string }
  | { copy_file_id: string }

// queueDownloads hands the drive file ids of restored copies to the download
// queue and returns the notice the page shows: how many were added, and how
// many same-name files the configured conflict policy skipped. Copy follows
// the process-wide language unless the caller passes one.
export async function queueDownloads(items: DownloadItem[], lang?: Lang): Promise<string> {
  const res = await apiPost<{ created: unknown[]; skipped: string[] }>('downloads', { items })
  const t = makeT(lang ?? getLang())
  const skipped = res.skipped?.length
    ? t('download.queued_skipped').replace('{n}', String(res.skipped.length))
    : ''
  return (
    t('download.queued').replace('{n}', String(res.created.length)).replace('{skipped}', skipped)
  )
}

// markDownloads records or clears the manual 已下载 state. It is a correction,
// not a blacklist: a later successful download records the history again.
export async function markDownloads(items: DownloadMarkItem[], downloaded: boolean, lang?: Lang): Promise<string> {
  await apiPost('download-history/mark', { downloaded, items })
  const t = makeT(lang ?? getLang())
  return t(downloaded ? 'download.marked_downloaded' : 'download.marked_not_downloaded')
}

// markActionLabel is the single menu entry for the current selection: every
// item already downloaded means the only thing left to do is unmark.
export function markActionLabel(items: { downloaded?: boolean }[], lang?: Lang): string | null {
  if (items.length === 0) return null
  const t = makeT(lang ?? getLang())
  return items.every((f) => f.downloaded) ? t('download.mark_not_downloaded') : t('download.mark_downloaded')
}

// downloadErrorMessage says what to do about a failed download request: a
// missing download folder is a setup step, not an error to read out.
export function downloadErrorMessage(err: unknown, lang?: Lang): string {
  const t = makeT(lang ?? getLang())
  return err instanceof ApiError && err.code === 'download_dir_unset'
    ? t('download.dir_unset')
    : (err as Error).message
}
