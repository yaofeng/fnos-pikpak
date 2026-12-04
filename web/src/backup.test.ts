import { describe, expect, it, test } from 'vitest'
import {
  attachPassphrase,
  backupFilename,
  filenameFromDisposition,
  isEncryptedBackup,
  restoreSummary,
  type RestoreResult,
} from './backup'

describe('backupFilename', () => {
  test('stamps the local date in YYYYMMDD', () => {
    expect(backupFilename(new Date(2026, 10, 23))).toBe('pikpak-backup-20261123.json')
    expect(backupFilename(new Date(2026, 0, 5))).toBe('pikpak-backup-20260105.json')
  })
})

describe('filenameFromDisposition', () => {
  test('reads a quoted filename', () => {
    expect(filenameFromDisposition('attachment; filename="pikpak-backup-20261123.json"')).toBe(
      'pikpak-backup-20261123.json',
    )
  })

  test('reads an unquoted filename', () => {
    expect(filenameFromDisposition('attachment; filename=pikpak-backup.json')).toBe('pikpak-backup.json')
  })

  test('falls back when the header is missing or empty', () => {
    expect(filenameFromDisposition(null)).toBe('pikpak-backup.json')
    expect(filenameFromDisposition('attachment')).toBe('pikpak-backup.json')
  })
})

describe('restoreSummary', () => {
  const result: RestoreResult = {
    settings_overwritten: 4,
    share_favorites: { added: 2, skipped: 1 },
    video_favorites: { added: 3, skipped: 5 },
    video_groups: { added: 1, merged: 2 },
    accounts: { added: 2, skipped: 3 },
  }

  test('names every count the restore reports', () => {
    const text = restoreSummary(result)
    expect(text).toContain('设置已覆盖 4 项')
    expect(text).toContain('分享收藏新增 2、跳过 1')
    expect(text).toContain('视频收藏新增 3、跳过 5')
    expect(text).toContain('分组新增 1、合并 2')
    expect(text).toContain('账号新增 2、已存在 3')
  })
})

describe('restoreSummary（en）', () => {
  it('按英文输出恢复摘要', () => {
    const result: RestoreResult = {
      settings_overwritten: 2,
      share_favorites: { added: 3, skipped: 1 },
      video_favorites: { added: 4, skipped: 2 },
      video_groups: { added: 1, merged: 5 },
      accounts: { added: 2, skipped: 3 },
    }
    expect(restoreSummary(result, 'en')).toBe(
      '2 settings overwritten; share favorites: 3 added, 1 skipped; video favorites: 4 added, 2 skipped; groups: 1 added, 5 merged; accounts: 2 added, 3 already existed',
    )
  })
})

it('detects encrypted backups and leaves plain files alone', () => {
  expect(isEncryptedBackup('{"format":2,"encrypted":true}')).toBe(true)
  expect(isEncryptedBackup('{"format":1}')).toBe(false)
  expect(isEncryptedBackup('not json')).toBe(false)
})
it('attaches a passphrase without dropping envelope fields', () => {
  const out = JSON.parse(attachPassphrase('{"format":2,"encrypted":true}', 'correct horse battery'))
  expect(out.passphrase).toBe('correct horse battery')
  expect(out.encrypted).toBe(true)
})
it('summarises account counts', () => {
  const s = restoreSummary({settings_overwritten:0, share_favorites:{added:0,skipped:0},
    video_favorites:{added:0,skipped:0}, video_groups:{added:0,merged:0}, accounts:{added:2,skipped:1}}, 'en')
  expect(s).toContain('2')
  expect(s).toContain('1')
})
