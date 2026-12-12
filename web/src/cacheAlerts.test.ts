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
    // last_failure_run_id is the persistent failure event; 0 means never.
    last_failure_run_id: 0,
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
        last_failure_run_id: 5,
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
    const failed = status(
      item({ attempted_at: 'T2', status: 'failed', error: 'boom', last_failure_run_id: 5 }),
    )
    expect(cacheAlerts(prev, failed)).toHaveLength(1)
    expect(cacheAlerts(failed, failed)).toEqual([])
  })

  test('a sibling success does not re-report the same old failure', () => {
    const failed = item({
      attempted_at: 'T2',
      status: 'failed',
      error: 'boom',
      last_failure_run_id: 5,
    })
    const prev = status(failed)
    // A sibling directory completed: attempted_at moved, the failure run did not.
    const next = status({ ...failed, attempted_at: 'T3' })
    expect(cacheAlerts(prev, next)).toEqual([])
  })

  test('a new failed run reports once even without an attempted_at change', () => {
    const prev = status(item({ attempted_at: 'T2', status: 'failed', error: 'boom', last_failure_run_id: 5 }))
    const next = status(item({ attempted_at: 'T2', status: 'failed', error: 'boom again', last_failure_run_id: 6 }))
    expect(cacheAlerts(prev, next)).toHaveLength(1)
    expect(cacheAlerts(next, next)).toEqual([])
  })

  test('a failure that healed between polls is not reported afterwards', () => {
    const prev = status(item({ attempted_at: 'T2', status: 'failed', error: 'boom', last_failure_run_id: 5 }))
    // It failed again and recovered before this poll: the run id advanced but
    // there is nothing failed to report now.
    const next = status(item({ attempted_at: 'T3', status: 'indexed', indexed_at: 'T3', last_failure_run_id: 6 }))
    expect(cacheAlerts(prev, next)).toEqual([])
  })

  test('a partial pass alerts only on the transition into partial', () => {
    const indexed = status(item({ attempted_at: 'T1', status: 'indexed', indexed_at: 'T1' }))
    const partial = status(
      item({ attempted_at: 'T2', status: 'partial', truncated: true, dirs: 2, entries: 5 }),
    )
    expect(cacheAlerts(indexed, partial)).toHaveLength(1)
    // A later poll with a newer attempted_at but still partial stays quiet.
    expect(cacheAlerts(partial, { ...partial, items: [{ ...partial.items[0], attempted_at: 'T3' }] })).toEqual([])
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
          last_failure_run_id: 5,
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
