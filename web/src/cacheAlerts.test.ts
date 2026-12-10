import { beforeEach, describe, expect, test } from 'vitest'
import { cacheAlerts, reportCacheAlerts, resetCacheAlerts } from './cacheAlerts'
import { makeT } from './i18n'
import type { CacheStatus, CacheStatusItem } from './settings'
import { getHistory, resetToasts } from './toast'

function item(overrides: Partial<CacheStatusItem>): CacheStatusItem {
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
    ...overrides,
  }
}

function status(...items: CacheStatusItem[]): CacheStatus {
  return { items, totals: { shares: items.length, dirs: 0, entries: 0 } }
}

const t = makeT('zh-CN')

describe('cacheAlerts', () => {
  test('the first snapshot is a baseline, not a burst of old failures', () => {
    const old = status(item({ attempted_at: 'T1', error: 'boom', status: 'failed' }))
    expect(cacheAlerts(null, old)).toEqual([])
  })

  test('a new failed attempt reports its cause and retry time', () => {
    const prev = status(item({ attempted_at: 'T1', status: 'indexed', indexed_at: 'T1' }))
    const next = status(
      item({
        attempted_at: 'T2',
        status: 'failed',
        error: 'pikpak: api error (http 500)',
        error_kind: 'server',
        next_retry_at: '2026-12-10T03:30:00Z',
      }),
    )
    expect(cacheAlerts(prev, next)).toEqual([
      {
        shareID: 'S1',
        name: '资料合集',
        kind: 'error',
        error: 'pikpak: api error (http 500)',
        nextRetryAt: '2026-12-10T03:30:00Z',
      },
    ])
  })

  test('a truncated pass reports a partial index, not an error', () => {
    const prev = status(item({ attempted_at: 'T1', status: 'indexed', indexed_at: 'T1' }))
    const next = status(
      item({ attempted_at: 'T2', status: 'partial', truncated: true, dirs: 2, entries: 5 }),
    )
    expect(cacheAlerts(prev, next)).toEqual([
      { shareID: 'S1', name: '资料合集', kind: 'partial', error: '', nextRetryAt: '' },
    ])
  })

  test('one attempt reports once, however often it is polled', () => {
    const prev = status(item({ attempted_at: 'T1', status: 'indexed', indexed_at: 'T1' }))
    const failed = status(item({ attempted_at: 'T2', status: 'failed', error: 'boom' }))
    expect(cacheAlerts(prev, failed)).toHaveLength(1)
    expect(cacheAlerts(failed, failed)).toEqual([])
  })

  test('a share the previous snapshot never saw is left alone', () => {
    const prev = status(item({ share_id: 'S1', attempted_at: 'T1' }))
    const next = status(
      item({ share_id: 'S1', attempted_at: 'T1' }),
      item({ share_id: 'S2', attempted_at: 'T9', status: 'failed', error: 'boom' }),
    )
    expect(cacheAlerts(prev, next)).toEqual([])
  })
})

describe('reportCacheAlerts', () => {
  beforeEach(() => {
    resetToasts()
    resetCacheAlerts()
  })

  test('a failure lands in the message center with its retry window', () => {
    reportCacheAlerts(status(item({ attempted_at: 'T1' })), t)
    reportCacheAlerts(
      status(
        item({
          attempted_at: 'T2',
          status: 'failed',
          error: 'pikpak: api error (http 500)',
          error_kind: 'server',
          next_retry_at: '2026-12-10T03:30:00Z',
        }),
      ),
      t,
    )
    const history = getHistory()
    expect(history).toHaveLength(1)
    expect(history[0].kind).toBe('error')
    expect(history[0].message).toContain('资料合集')
    expect(history[0].message).toContain('pikpak: api error (http 500)')
    expect(history[0].detail).toContain('重试')
  })

  test('an interrupted pass lands as a warning', () => {
    reportCacheAlerts(status(item({ attempted_at: 'T1' })), t)
    reportCacheAlerts(status(item({ attempted_at: 'T2', status: 'partial', truncated: true })), t)
    const history = getHistory()
    expect(history).toHaveLength(1)
    expect(history[0].kind).toBe('warn')
    expect(history[0].message).toContain('资料合集')
  })
})
