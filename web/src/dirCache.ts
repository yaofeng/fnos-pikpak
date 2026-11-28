// dirCache persists directory listings to localStorage so a reload paints the
// last known rows immediately while the fresh listing loads. savedAt decides
// freshness (entries older than a day read as stale), touchedAt drives LRU
// eviction past the 300-entry cap. Storage and the clock are injectable so
// tests run in plain node; the browser default is window.localStorage, with an
// in-memory fallback when window is absent. Key scans walk length/key(i) and
// filter on the versioned prefix, so neighbouring keys are never touched.

export type DirEntry<V> = { value: V; savedAt: number; touchedAt: number }

// The five members this module needs; any Storage-compatible object (real
// localStorage included) satisfies it without demanding Storage's full face.
type CacheStorage = Pick<Storage, 'getItem' | 'setItem' | 'removeItem' | 'length' | 'key'>

const PREFIX = 'pikpak-dircache:v1:'
const FRESH_MS = 24 * 60 * 60 * 1000
const DEFAULT_LIMIT = 300

const memoryFallback: CacheStorage = (() => {
  const map = new Map<string, string>()
  return {
    getItem: (key) => map.get(key) ?? null,
    setItem: (key, value) => void map.set(key, value),
    removeItem: (key) => void map.delete(key),
    get length() {
      return map.size
    },
    key: (index) => [...map.keys()][index] ?? null,
  }
})()

function defaultStorage(): CacheStorage {
  return typeof window === 'undefined' ? memoryFallback : window.localStorage
}

let storage: CacheStorage = defaultStorage()
let now: () => number = Date.now
let limit = DEFAULT_LIMIT

// Every call starts from the defaults and applies the overrides, so a bare
// configureDirCache() restores window.localStorage / Date.now / 300.
export function configureDirCache(opts?: {
  storage?: CacheStorage
  now?: () => number
  limit?: number
}) {
  storage = opts?.storage ?? defaultStorage()
  now = opts?.now ?? Date.now
  limit = opts?.limit ?? DEFAULT_LIMIT
}

// storageKey namespaces and percent-encodes logical keys, so ':' or unicode in
// a key still round-trips through the flat storage namespace.
function storageKey(key: string): string {
  return PREFIX + encodeURIComponent(key)
}

function ourKeys(): string[] {
  const keys: string[] = []
  for (let i = 0; i < storage.length; i++) {
    const sk = storage.key(i)
    if (sk !== null && sk.startsWith(PREFIX)) keys.push(sk)
  }
  return keys
}

type StoredEntry = { sk: string; touchedAt: number }

// oldestFirst lists our entries by touchedAt, corrupt ones first (they carry no
// usable touchedAt, so eviction treats them as the oldest). `keep` is excluded
// so a fresh write is never its own eviction victim on a timestamp tie.
function oldestFirst(keep?: string): StoredEntry[] {
  const entries: StoredEntry[] = []
  for (const sk of ourKeys()) {
    let touchedAt = Number.NEGATIVE_INFINITY
    try {
      const parsed = JSON.parse(storage.getItem(sk) ?? '') as { touchedAt?: unknown }
      if (typeof parsed?.touchedAt === 'number') touchedAt = parsed.touchedAt
    } catch {
      // corrupt or missing payload: keep the -Infinity default
    }
    entries.push({ sk, touchedAt })
  }
  return entries
    .filter((e) => e.sk !== keep)
    .sort((a, b) => a.touchedAt - b.touchedAt)
}

// put writes one entry, shedding our oldest keys only when storage answers a
// quota error, and gives up silently once nothing of ours is left to shed.
function put(sk: string, raw: string): boolean {
  try {
    storage.setItem(sk, raw)
    return true
  } catch {
    for (const e of oldestFirst()) {
      storage.removeItem(e.sk)
      try {
        storage.setItem(sk, raw)
        return true
      } catch {
        // still out of room; keep shedding
      }
    }
    return false
  }
}

// After a write the count can exceed limit by one; drop lowest touchedAt until
// it fits. With limit ≥ 1 there is always a victim besides the fresh key.
function evictBelowLimit(keep: string) {
  let excess = ourKeys().length - limit
  for (const e of oldestFirst(keep)) {
    if (excess <= 0) break
    storage.removeItem(e.sk)
    excess -= 1
  }
}

export function writeDir<V>(key: string, value: V): void {
  const t = now()
  const sk = storageKey(key)
  put(sk, JSON.stringify({ value, savedAt: t, touchedAt: t }))
  evictBelowLimit(sk)
}

export function readDir<V>(key: string): { entry: DirEntry<V>; fresh: boolean } | null {
  const sk = storageKey(key)
  const raw = storage.getItem(sk)
  if (raw === null) return null
  let entry: unknown
  try {
    entry = JSON.parse(raw)
  } catch {
    // A corrupt payload can only confuse callers; drop it and report a miss.
    storage.removeItem(sk)
    return null
  }
  if (entry === null || typeof entry !== 'object') {
    storage.removeItem(sk)
    return null
  }
  const dir = entry as DirEntry<V>
  // A hit refreshes touchedAt so eviction stays least-recently-used; persisting
  // the touch is best-effort, the in-memory value still orders this session.
  const t = now()
  dir.touchedAt = t
  try {
    storage.setItem(sk, JSON.stringify(dir))
  } catch {
    // quota-full touch: harmless to skip
  }
  return { entry: dir, fresh: t - dir.savedAt < FRESH_MS }
}

export function dropDir(key: string): void {
  storage.removeItem(storageKey(key))
}

export function dropPrefix(prefix: string): void {
  for (const sk of ourKeys()) {
    let logical: string
    try {
      logical = decodeURIComponent(sk.slice(PREFIX.length))
    } catch {
      continue // prefix-matched but not decodable; not ours to interpret
    }
    if (logical.startsWith(prefix)) storage.removeItem(sk)
  }
}

export function dropAll(): void {
  for (const sk of ourKeys()) storage.removeItem(sk)
}
