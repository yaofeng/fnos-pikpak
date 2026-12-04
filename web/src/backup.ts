// A backup is plain JSON. These helpers keep the download filename and the
// restore summary out of the page, so both can be unit tested without a DOM.

import { getLang, makeT, type Lang } from './i18n'

type RestoreCounts = { added: number; skipped: number }
type RestoreGroupCounts = { added: number; merged: number }

export type RestoreResult = {
  settings_overwritten: number
  share_favorites: RestoreCounts
  video_favorites: RestoreCounts
  video_groups: RestoreGroupCounts
  accounts: RestoreCounts
}

function pad2(n: number): string {
  return n < 10 ? `0${n}` : String(n)
}

// backupFilename matches the server's Content-Disposition name, so a browser
// that ignores the header still saves the file under the same name.
export function backupFilename(date: Date): string {
  return `pikpak-backup-${date.getFullYear()}${pad2(date.getMonth() + 1)}${pad2(date.getDate())}.json`
}

// filenameFromDisposition reads the name a download response suggested. A
// missing or unreadable header falls back to the base name.
export function filenameFromDisposition(header: string | null): string {
  if (!header) return 'pikpak-backup.json'
  const match = /filename\*?=(?:UTF-8'')?"?([^";]+)"?/i.exec(header)
  const name = match?.[1]?.trim()
  return name || 'pikpak-backup.json'
}

// restoreSummary is the line shown after an import: every count the server
// reports, in the order the page lists the data. Copy comes from the i18n
// table; the process-wide language applies unless the caller passes one.
export function restoreSummary(result: RestoreResult, lang?: Lang): string {
  const t = makeT(lang ?? getLang())
  const parts = [
    t('backup.summary_settings').replace('{n}', String(result.settings_overwritten)),
    t('backup.summary_share')
      .replace('{a}', String(result.share_favorites.added))
      .replace('{s}', String(result.share_favorites.skipped)),
    t('backup.summary_video')
      .replace('{a}', String(result.video_favorites.added))
      .replace('{s}', String(result.video_favorites.skipped)),
    t('backup.summary_groups')
      .replace('{a}', String(result.video_groups.added))
      .replace('{m}', String(result.video_groups.merged)),
    t('backup.summary_accounts')
      .replace('{a}', String(result.accounts.added))
      .replace('{s}', String(result.accounts.skipped)),
  ]
  return parts.join(lang === 'en' ? '; ' : '；')
}

// isEncryptedBackup tells a full (passphrase-protected) backup apart from a
// plain one before the page asks for the passphrase. Text that is not JSON is
// simply not an encrypted backup.
export function isEncryptedBackup(text: string): boolean {
  try {
    return JSON.parse(text)?.encrypted === true
  } catch {
    return false
  }
}

// attachPassphrase adds the passphrase to an encrypted envelope without
// touching any of its other fields, so it can be sent to the restore endpoint.
export function attachPassphrase(text: string, passphrase: string): string {
  return JSON.stringify({ ...JSON.parse(text), passphrase })
}
