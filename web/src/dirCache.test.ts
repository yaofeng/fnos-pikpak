import { beforeEach, describe, expect, it } from 'vitest'
import { configureDirCache, dropAll, dropDir, dropPrefix, readDir, writeDir } from './dirCache'

// Minimal Storage-compatible stubs over a Map. Enumeration goes through
// length/key(i), matching how the module must treat real localStorage.
function makeStorage() {
  const map = new Map<string, string>()
  return {
    map,
    getItem: (key: string) => map.get(key) ?? null,
    setItem: (key: string, value: string) => void map.set(key, value),
    removeItem: (key: string) => void map.delete(key),
    get length() {
      return map.size
    },
    key: (index: number) => [...map.keys()][index] ?? null,
  }
}

function quotaError() {
  const err = new Error('quota exceeded')
  err.name = 'QuotaExceededError'
  return err
}

// Stub that throws on any write that would exceed `max` entries, standing in
// for localStorage quota pressure. max=0 rejects every write outright.
function makeQuotaStorage(max: number) {
  const map = new Map<string, string>()
  return {
    map,
    getItem: (key: string) => map.get(key) ?? null,
    setItem: (key: string, value: string) => {
      if (!map.has(key) && map.size >= max) throw quotaError()
      map.set(key, value)
    },
    removeItem: (key: string) => void map.delete(key),
    get length() {
      return map.size
    },
    key: (index: number) => [...map.keys()][index] ?? null,
  }
}

const PREFIX = 'pikpak-dircache:v1:'
const rawKey = (key: string) => PREFIX + encodeURIComponent(key)

let store: ReturnType<typeof makeStorage>
let t: number

beforeEach(() => {
  store = makeStorage()
  t = 1_700_000_000_000
  configureDirCache({ storage: store, now: () => t, limit: 300 })
})

describe('dirCache', () => {
  it('writes and reads back a value', () => {
    writeDir('files:a', { items: [1] })
    const hit = readDir<{ items: number[] }>('files:a')
    expect(hit?.fresh).toBe(true)
    expect(hit?.entry.value).toEqual({ items: [1] })
    expect(hit?.entry.savedAt).toBe(t)
    expect(hit?.entry.touchedAt).toBe(t) // 命中即触碰
    expect(store.getItem(rawKey('files:a'))).not.toBeNull()
  })

  it('marks entries stale after 24h', () => {
    writeDir('stale:a', { n: 1 })
    t += 24 * 60 * 60 * 1000 - 1
    expect(readDir('stale:a')?.fresh).toBe(true)
    t += 1
    expect(readDir('stale:a')?.fresh).toBe(false)
  })

  it('evicts the least recently touched beyond the limit', () => {
    configureDirCache({ storage: store, now: () => t, limit: 2 })
    t = 1000
    writeDir('l:a', 'a')
    t = 2000
    writeDir('l:b', 'b')
    t = 3000
    readDir('l:a') // touch a so it outlives b
    t = 4000
    writeDir('l:c', 'c') // third entry over limit 2 → b (least recently touched) goes
    expect(readDir('l:a')?.entry.value).toBe('a')
    expect(readDir('l:b')).toBeNull()
    expect(readDir('l:c')?.entry.value).toBe('c')
  })

  it('drops corrupt entries on read', () => {
    store.setItem(rawKey('c:a'), 'not json')
    expect(readDir('c:a')).toBeNull()
    expect(store.getItem(rawKey('c:a'))).toBeNull()
  })

  it('degrades gracefully on quota errors', () => {
    const quota = makeQuotaStorage(1)
    configureDirCache({ storage: quota, now: () => t })
    writeDir('q:a', { n: 1 })
    writeDir('q:b', { n: 2 })
    expect(readDir('q:a')).toBeNull() // shed to make room for b
    expect(readDir('q:b')?.entry.value).toEqual({ n: 2 })
    expect(quota.map.size).toBe(1)
    configureDirCache({ storage: makeQuotaStorage(0), now: () => t })
    expect(() => writeDir('q:c', 1)).not.toThrow() // nothing sheddable: silent give-up
    expect(readDir('q:c')).toBeNull()
  })

  it('dropPrefix / dropDir / dropAll leave foreign keys alone', () => {
    writeDir('f:a', 1)
    writeDir('f:b', 2)
    store.setItem('other', 'keepme')
    dropPrefix('f:')
    expect(store.getItem(rawKey('f:a'))).toBeNull()
    expect(store.getItem(rawKey('f:b'))).toBeNull()
    expect(store.getItem('other')).toBe('keepme')
    writeDir('f:c', 3)
    dropDir('f:c')
    expect(store.getItem(rawKey('f:c'))).toBeNull()
    expect(store.getItem('other')).toBe('keepme')
    writeDir('f:d', 4)
    dropAll()
    expect(store.map.size).toBe(1)
    expect(store.getItem('other')).toBe('keepme')
  })
})
