// A share crawl runs on the server, so the status poll is the only place the
// app learns a pass has ended — and until this module existed, a failed or
// interrupted pass only changed a table cell the user was not looking at.
// reportCacheAlerts diffs two snapshots and reports each finished attempt
// once: failures land in the message center as errors, interrupted passes as
// warnings. The previous snapshot is module state so the settings page and the
// cache manager, which poll the same route, never report the same attempt
// twice.
import { dateText } from './dates'
import type { CacheStatus } from './settings'
import { notify } from './toast'

export type CacheAlert = {
  shareID: string
  name: string
  kind: 'error' | 'partial'
  error: string
  nextRetryAt: string
}

// cacheAlerts is the pure diff: a share earns an alert only when its last
// attempt is new. The first snapshot is a baseline, not a burst of history,
// and a share the previous snapshot never saw is left alone — there is no way
// to tell a fresh failure from a state that predates the page.
export function cacheAlerts(prev: CacheStatus | null, next: CacheStatus | null): CacheAlert[] {
  if (!prev || !next) return []
  const before = new Map(prev.items.map((row) => [row.share_id, row]))
  const out: CacheAlert[] = []
  for (const item of next.items) {
    const old = before.get(item.share_id)
    if (!old) continue
    if (!item.attempted_at || item.attempted_at === old.attempted_at) continue
    const failed = item.error !== '' || item.status === 'failed'
    const partial = item.truncated || item.status === 'partial'
    if (!failed && !partial) continue
    out.push({
      shareID: item.share_id,
      name: item.share_title || item.share_id,
      kind: failed ? 'error' : 'partial',
      error: item.error,
      nextRetryAt: item.next_retry_at,
    })
  }
  return out
}

let last: CacheStatus | null = null

// resetCacheAlerts forgets the baseline; tests use it, and a fresh page load
// after a reload starts from nothing.
export function resetCacheAlerts() {
  last = null
}

// reportCacheAlerts diffs, remembers, and notifies. Returns what it reported
// so a caller can react further.
export function reportCacheAlerts(next: CacheStatus | null, t: (key: string) => string): CacheAlert[] {
  const alerts = cacheAlerts(last, next)
  last = next
  for (const alert of alerts) {
    if (alert.kind === 'error') {
      const detail = alert.nextRetryAt
        ? t('cache.alert_retry_at').replace('{time}', dateText(alert.nextRetryAt))
        : undefined
      notify(
        t('cache.alert_failed').replace('{name}', alert.name).replace('{error}', alert.error),
        'error',
        detail,
      )
      continue
    }
    notify(
      t('cache.alert_partial').replace('{name}', alert.name),
      'warn',
      t('cache.alert_partial_detail'),
    )
  }
  return alerts
}