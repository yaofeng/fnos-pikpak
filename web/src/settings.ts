// Settings are split in two scopes: the transfer queue reads its concurrency
// from the global table, while conflict policy, play mode and language are
// per fnOS user. Keeping the key lists here stops a form from writing one
// scope into the other.
export type SettingValues = Record<string, string>

export const globalSettingKeys = ['download_concurrency', 'search_api_key'] as const
export const userSettingKeys = [
  'conflict',
  'play_mode',
  'player',
  'tile_size',
  'language',
  'search_scope',
  'download_dir',
] as const

export function pickSettings(all: SettingValues, keys: readonly string[]): SettingValues {
  const out: SettingValues = {}
  for (const key of keys) {
    if (all[key] !== undefined) out[key] = all[key]
  }
  return out
}

// changedSettings returns only the keys whose value differs, so a save does not
// rewrite settings the user never touched.
export function changedSettings(current: SettingValues, next: SettingValues): SettingValues {
  const out: SettingValues = {}
  for (const [key, value] of Object.entries(next)) {
    if (current[key] !== value) out[key] = value
  }
  return out
}

// CacheStatus mirrors GET /api/share-cache/status: one row per favourite plus
// the totals the settings card and the favourites page both read.
export type CacheStatusItem = {
  share_id: string
  // False for imported cache whose share was never added to the favorites.
  favorited: boolean
  share_title: string
  owner: string
  indexed_at: string
  attempted_at: string
  dirs: number
  entries: number
  truncated: boolean
  error: string
  crawling: boolean
  folders_done: number
  entries_done: number
}

export type CacheStatus = {
  items: CacheStatusItem[]
  totals: { shares: number; dirs: number; entries: number }
}

export type CacheSummary = {
  shares: number
  dirs: number
  entries: number
  indexedAt: string
}

// laterIndexedAt keeps the newest non-empty stamp. Parsed times decide when
// both sides parse; an unreadable value falls back to lexicographic order so a
// status row with an odd timestamp still cannot hide a plain ISO one.
function laterIndexedAt(current: string, candidate: string): string {
  if (!candidate) return current
  if (!current) return candidate
  const a = Date.parse(current)
  const b = Date.parse(candidate)
  if (!Number.isNaN(a) && !Number.isNaN(b)) return b >= a ? candidate : current
  return candidate > current ? candidate : current
}

// cacheShareIndexing reports whether one share is still crawling or has never
// finished an index. A search against such a share may be missing rows, so the
// share browser warns instead of presenting a partial answer as complete.
export function cacheShareIndexing(status: CacheStatus | null | undefined, shareID: string): boolean {
  if (!shareID) return false
  const item = status?.items?.find((row) => row.share_id === shareID)
  return Boolean(item && (item.crawling || !item.indexed_at))
}

// cacheSummary condenses the status route into the numbers the settings card
// shows. A missing or failed status reads as an empty cache, never a crash.
export function cacheSummary(status: CacheStatus | null | undefined): CacheSummary {
  if (!status?.totals) return { shares: 0, dirs: 0, entries: 0, indexedAt: '' }
  let indexedAt = ''
  for (const item of status.items ?? []) {
    indexedAt = laterIndexedAt(indexedAt, item?.indexed_at ?? '')
  }
  return {
    shares: status.totals.shares ?? 0,
    dirs: status.totals.dirs ?? 0,
    entries: status.totals.entries ?? 0,
    indexedAt,
  }
}
