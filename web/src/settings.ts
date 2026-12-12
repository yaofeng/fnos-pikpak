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
  // updated_at is when the cached rows were last touched: the interruption
  // time for a partial pass, the completion time for a full one.
  updated_at: string
  // status is the server's one-word verdict: crawling, partial, failed,
  // indexed or never.
  status: string
  dirs: number
  entries: number
  truncated: boolean
  error: string
  // error_kind names the failure category, next_retry_at the derived moment
  // the crawler tries again.
  error_kind: string
  next_retry_at: string
  // last_failure_run_id is the newest failed audit run for this share; 0 means
  // it never failed. It changes only on a real new failure.
  last_failure_run_id: number
  crawling: boolean
  folders_done: number
  entries_done: number
}

// LegacyCleanupStatus mirrors GET /api/share-cache/status's cache.legacy: the
// one-time removal of the pre-split cache tables from pikpak.db. rows and
// reclaimable_bytes are sampled once by the server; freed_bytes is filled in
// after a successful cleanup.
export type LegacyCleanupStatus = {
  cleaned: boolean
  running: boolean
  rows: number
  reclaimable_bytes: number
  freed_bytes?: number
  last_error: string
}

// CacheRetentionResult mirrors one RunRetention pass: what was archived,
// deleted or evicted, and the sizes before and after.
export type CacheRetentionResult = {
  deleted_shares: number
  deleted_dirs: number
  deleted_entries: number
  freed_bytes: number
  archived: string[]
  evicted_shares: string[]
  cold_shares: number
  cold_bytes: number
  cache_bytes_before: number
  cache_bytes_after: number
  max_bytes: number
  ran_at: string
}

// CacheUsage mirrors GET /api/share-cache/status's cache.usage: the on-disk
// footprint, the configured cap, the remaining cold data and the last cleanup.
export type CacheUsage = {
  enabled: boolean
  bytes: number
  limit_bytes: number
  cold_bytes: number
  cold_shares: number
  last_retention_at: string
  last_result?: CacheRetentionResult
}

export type CacheStatus = {
  items: CacheStatusItem[]
  totals: { shares: number; dirs: number; entries: number }
  cache?: {
    enabled: boolean
    migration?: { running: boolean; finished: boolean }
    legacy?: LegacyCleanupStatus
    usage?: CacheUsage
  }
}

// cacheUsagePercent is the usage figure's percentage, clamped to 0..100. A
// missing cache or an unknown cap has no percentage to show.
export function cacheUsagePercent(usage: CacheUsage | null | undefined): number | null {
  if (!usage || usage.limit_bytes <= 0) return null
  const percent = Math.round((usage.bytes / usage.limit_bytes) * 100)
  return Math.max(0, Math.min(100, percent))
}

// canCleanLegacyCache is the settings button's enabled state: the split must be
// on, the one-time copy finished, and old rows must still exist. A running or
// completed cleanup disables it too.
export function canCleanLegacyCache(cache: CacheStatus['cache'] | undefined | null): boolean {
  if (!cache?.enabled) return false
  if (cache.migration && !cache.migration.finished) return false
  const legacy = cache.legacy
  if (!legacy || legacy.running || legacy.cleaned) return false
  return legacy.rows > 0
}

// showLegacyCleanup decides whether the settings block exists at all. Once the
// cleanup finished (or there was never anything to clean), the block is gone
// instead of lingering as a disabled "freed 0 B" row; while the background
// task runs it stays visible so progress is watchable.
export function showLegacyCleanup(legacy: LegacyCleanupStatus | undefined | null): boolean {
  if (!legacy) return false
  return legacy.running || (!legacy.cleaned && legacy.rows > 0)
}

// legacyCleanupBytes is what the button reports: the reclaimable space before
// cleanup, the freed space after it.
export function legacyCleanupBytes(legacy: LegacyCleanupStatus | undefined | null): number {
  if (!legacy) return 0
  if (legacy.cleaned) return legacy.freed_bytes ?? 0
  return legacy.reclaimable_bytes
}

export type CacheSummary = {
  shares: number
  dirs: number
  entries: number
  indexedAt: string
}

// DiagDatabaseSize is the About card's one-line storage figure: the total of
// the business database and, when the split is on and pikpak-cache.db exists,
// the cache database. GET /api/diag always reports db_bytes; cache_db_bytes is
// absent with PIKPAK_CACHE_DB=off or a missing cache file, and the card then
// shows the business size alone.
export type DiagDatabaseSize = { total: number; business: number; cache?: number }

export function diagDatabaseSize(
  diag: { db_bytes?: number; cache_db_bytes?: number } | null,
): DiagDatabaseSize | null {
  if (!diag) return null
  const business = diag.db_bytes ?? 0
  const cache =
    diag.cache_db_bytes !== undefined && diag.cache_db_bytes > 0 ? diag.cache_db_bytes : undefined
  if (cache === undefined) return { total: business, business }
  return { total: business + cache, business, cache }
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
  // A partial pass has rows but no complete index, so a search over it is
  // still incomplete and must say so.
  return Boolean(item && (item.crawling || item.truncated || !item.indexed_at))
}

// cacheStatusKey picks the label for one share's state. The server's status
// wins; the flags are the fallback for payloads from an older build.
export function cacheStatusKey(item: CacheStatusItem): string {
  if (item.crawling) return 'cache.indexing'
  const status = item.status || (item.truncated ? 'partial' : item.error ? 'failed' : item.indexed_at ? 'indexed' : 'never')
  switch (status) {
    case 'partial':
      return 'cache.status_partial'
    case 'failed':
      return 'cache.status_error'
    case 'indexed':
      return 'cache.status_indexed'
  }
  return 'cache.never'
}

// cacheUpdatedAt is the time shown in the 更新时间 column. A partial pass is
// stamped when it stopped, not when it started; a never-attempted share has
// nothing to show.
export function cacheUpdatedAt(item: CacheStatusItem): string {
  if (item.updated_at) return item.updated_at
  if (item.truncated) return item.attempted_at
  return item.indexed_at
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
