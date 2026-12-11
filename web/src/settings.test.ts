import { describe, expect, test } from 'vitest'
import {
  cacheShareIndexing,
  cacheStatusKey,
  cacheSummary,
  cacheUpdatedAt,
  changedSettings,
  diagDatabaseSizes,
  globalSettingKeys,
  pickSettings,
  userSettingKeys,
  type CacheStatusItem,
} from './settings'

const all = {
  download_concurrency: '3',
  conflict: 'skip',
  play_mode: 'redirect',
  player: 'iina',
  tile_size: 'medium',
  language: 'en',
  download_dir: '/vol1/media',
}

describe('pickSettings', () => {
  test('keeps only the keys a form owns', () => {
    expect(pickSettings(all, globalSettingKeys)).toEqual({
      download_concurrency: '3',
        })
    expect(Object.keys(pickSettings(all, userSettingKeys)).sort()).toEqual([
      'conflict',
      'download_dir',
      'language',
      'play_mode',
      'player',
      'tile_size',
    ])
  })

  test('skips keys the server did not return', () => {
    const picked = pickSettings({ conflict: 'rename' }, userSettingKeys)
    expect(Object.keys(picked)).toEqual(['conflict'])
    expect(picked).toEqual({ conflict: 'rename' })
  })
})

describe('changedSettings', () => {
  test('returns only values that differ', () => {
    const next = { ...all, conflict: 'overwrite' }
    expect(changedSettings(all, next)).toEqual({ conflict: 'overwrite' })
  })

  test('returns nothing when nothing changed', () => {
    expect(changedSettings(all, { ...all })).toEqual({})
  })
})

function statusItem(overrides: Partial<CacheStatusItem>): CacheStatusItem {
  return {
    share_id: 'S1',
    favorited: true,
    share_title: '',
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

describe('cacheShareIndexing', () => {
  const status = (item: CacheStatusItem) => ({ items: [item], totals: { shares: 1, dirs: 0, entries: 0 } })

  test('flags a share that is crawling or has never completed an index', () => {
    expect(cacheShareIndexing(status(statusItem({ share_id: 'S1', crawling: true })), 'S1')).toBe(true)
    expect(cacheShareIndexing(status(statusItem({ share_id: 'S1', indexed_at: '' })), 'S1')).toBe(true)
  })

  test('is quiet for an indexed share and for an unknown share', () => {
    expect(cacheShareIndexing(status(statusItem({ share_id: 'S1', indexed_at: '2026-12-08T00:00:00Z' })), 'S1')).toBe(false)
    expect(cacheShareIndexing(status(statusItem({ share_id: 'S1' })), 'S2')).toBe(false)
    expect(cacheShareIndexing(null, 'S1')).toBe(false)
    expect(cacheShareIndexing(status(statusItem({ share_id: 'S1', crawling: true })), '')).toBe(false)
  })
})

describe('cacheSummary', () => {
  test('reads the totals and the latest indexed timestamp', () => {
    expect(
      cacheSummary({
        items: [
          statusItem({ indexed_at: '2026-12-01T10:00:00Z' }),
          statusItem({ indexed_at: '' }),
          statusItem({ indexed_at: '2026-12-03T10:00:00Z' }),
        ],
        totals: { shares: 3, dirs: 12, entries: 345 },
      }),
    ).toEqual({ shares: 3, dirs: 12, entries: 345, indexedAt: '2026-12-03T10:00:00Z' })
  })

  test('returns zeros and no timestamp when the status is missing or empty', () => {
    const zero = { shares: 0, dirs: 0, entries: 0, indexedAt: '' }
    expect(cacheSummary(undefined)).toEqual(zero)
    expect(cacheSummary(null)).toEqual(zero)
    expect(cacheSummary({ items: [], totals: { shares: 0, dirs: 0, entries: 0 } })).toEqual(zero)
  })
})

describe('cacheStatusKey', () => {
  // An older payload carries no status word, so the flags decide.
  const base = {
    share_id: 'S1',
    favorited: true,
    share_title: 'S1',
    owner: '',
    indexed_at: '',
    attempted_at: '',
    updated_at: '',
    status: '',
    dirs: 0,
    entries: 0,
    truncated: false,
    error: '',
    error_kind: '',
    next_retry_at: '',
    crawling: false,
    folders_done: 0,
    entries_done: 0,
  } as const

  test('a truncated pass reads as partial, not as never indexed', () => {
    expect(cacheStatusKey({ ...base, truncated: true } as never)).toBe('cache.status_partial')
  })

  test('the server status wins when it is there', () => {
    expect(cacheStatusKey({ ...base, status: 'partial' } as never)).toBe('cache.status_partial')
    expect(cacheStatusKey({ ...base, status: 'failed', error: 'boom' } as never)).toBe('cache.status_error')
    expect(cacheStatusKey({ ...base, status: 'indexed', indexed_at: 'T' } as never)).toBe('cache.status_indexed')
    expect(cacheStatusKey({ ...base, status: 'crawling', crawling: true } as never)).toBe('cache.indexing')
  })
})

describe('cacheUpdatedAt', () => {
  const base = { attempted_at: 'T2', indexed_at: 'T1', truncated: false }

  test('a partial pass is stamped when it stopped', () => {
    expect(cacheUpdatedAt({ ...base, truncated: true } as never)).toBe('T2')
  })

  test('a complete index keeps its own stamp', () => {
    expect(cacheUpdatedAt({ ...base } as never)).toBe('T1')
  })

  test('the server value is used when present', () => {
    expect(cacheUpdatedAt({ ...base, updated_at: 'T3' } as never)).toBe('T3')
  })
})

describe('diagDatabaseSizes', () => {
  test('shows the business and cache databases separately', () => {
    expect(diagDatabaseSizes({ db_bytes: 400, cache_db_bytes: 1500 })).toEqual([
      { kind: 'business', bytes: 400 },
      { kind: 'cache', bytes: 1500 },
    ])
  })

  test('falls back to the business database when the cache size is absent', () => {
    expect(diagDatabaseSizes({ db_bytes: 400 })).toEqual([{ kind: 'business', bytes: 400 }])
  })

  test('treats a zero cache size as absent', () => {
    expect(diagDatabaseSizes({ db_bytes: 400, cache_db_bytes: 0 })).toEqual([
      { kind: 'business', bytes: 400 },
    ])
  })

  test('returns no rows before the diagnostics response arrives', () => {
    expect(diagDatabaseSizes(null)).toEqual([])
  })
})
