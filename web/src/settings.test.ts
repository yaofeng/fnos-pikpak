import { describe, expect, test } from 'vitest'
import {
  cacheShareIndexing,
  cacheSummary,
  changedSettings,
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
    dirs: 0,
    entries: 0,
    truncated: false,
    error: '',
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
