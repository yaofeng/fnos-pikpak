import { describe, expect, test } from 'vitest'
import { cacheStatusView } from './cacheStatusView'
import { makeT, type Lang } from './i18n'
import type { CacheStatusItem } from './settings'

function item(overrides: Partial<CacheStatusItem> = {}): CacheStatusItem {
  return {
    share_id: 'S1',
    favorited: true,
    share_title: '资料合集',
    owner: '',
    indexed_at: '',
    attempted_at: '',
    updated_at: '',
    status: 'never',
    dirs: 0,
    entries: 0,
    truncated: false,
    error: '',
    error_kind: '',
    next_retry_at: '',
    crawling: false,
    folders_done: 0,
    entries_done: 0,
    last_failure_run_id: 0,
    ...overrides,
  }
}

function view(overrides: Partial<CacheStatusItem>, lang: Lang = 'zh-CN') {
  return cacheStatusView(item(overrides), makeT(lang))
}

describe('cacheStatusView', () => {
  test('a running crawl splits into a status line and a progress line', () => {
    expect(view({ crawling: true, status: 'crawling', folders_done: 3, entries_done: 120 })).toEqual({
      status: '正在索引',
      detail: '3 个目录，120 个条目',
      tone: 'muted',
    })
  })

  test('the progress line follows the active language', () => {
    expect(view({ crawling: true, folders_done: 3, entries_done: 120 }, 'en')).toEqual({
      status: 'Indexing',
      detail: '3 folders, 120 entries',
      tone: 'muted',
    })
  })

  test('a finished crawl drops the progress line', () => {
    expect(view({ status: 'indexed', indexed_at: 'T1', dirs: 2, entries: 5 })).toEqual({
      status: '已索引',
      detail: '',
      tone: 'muted',
    })
  })

  test('a never-indexed share stays a single line', () => {
    expect(view({})).toEqual({ status: '尚未索引', detail: '', tone: 'muted' })
  })

  test('a partial pass is a warning with no second line', () => {
    expect(view({ status: 'partial', truncated: true })).toEqual({
      status: '部分索引',
      detail: '',
      tone: 'warn',
    })
  })

  test('a failure keeps the error and puts the retry moment on the second line', () => {
    const out = view({
      status: 'failed',
      error: 'pikpak: unexpected EOF',
      next_retry_at: '2026-12-12T05:00:00Z',
    })
    expect(out.status).toBe('索引失败：pikpak: unexpected EOF')
    expect(out.detail).toContain('自动重试')
    expect(out.tone).toBe('error')
  })

  test('a failure without a retry moment stays a single line', () => {
    expect(view({ status: 'failed', error: 'boom' })).toEqual({
      status: '索引失败：boom',
      detail: '',
      tone: 'error',
    })
  })

  test('a translation without a separator stays one line instead of guessing', () => {
    const out = cacheStatusView(
      item({ crawling: true, folders_done: 3, entries_done: 120 }),
      (key) => (key === 'cache.indexing' ? 'Indexing 3 folders' : key),
    )
    expect(out).toEqual({ status: 'Indexing 3 folders', detail: '', tone: 'muted' })
  })
})