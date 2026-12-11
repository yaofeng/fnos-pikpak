// The share browser's cache-state helpers. Every browse response says whether
// the snapshot is stale, whether a background directory task is actually
// queued or running, and what the last refresh failure was. These pure
// functions turn that into the notice the page shows and the bounded silent
// refresh plan; the component only owns timers and rendering.

import type { ShareDirPage } from './shares'

export type ShareCacheNoticeKind = 'stale' | 'removed' | 'auth' | 'failed'

export type ShareCacheNotice = {
  kind: ShareCacheNoticeKind
  // textKey is the i18n key of the main line.
  textKey: string
  // updatedAt is when the displayed snapshot was fetched; empty when unknown.
  updatedAt: string
}

// ShareCacheState is the subset of a browse response the notice and the poll
// plan need, so the component can keep just this instead of a whole page.
export type ShareCacheState = {
  stale?: boolean
  fetched_at?: string
  error_kind?: string
  generation?: number
  refreshing?: boolean
}

// shareCacheNotice describes what the browser should say about its current
// snapshot. A failed refresh is more specific than plain staleness, so the
// error category wins; the rows on screen are always the last good snapshot.
export function shareCacheNotice(page: ShareCacheState): ShareCacheNotice | null {
  const errorKind = (page.error_kind ?? '').trim()
  const stale = page.stale === true
  if (!stale && !errorKind) return null
  const updatedAt = page.fetched_at ?? ''
  switch (errorKind) {
    case 'unavailable':
      return { kind: 'removed', textKey: 'share.cache_removed', updatedAt }
    case 'auth':
      return { kind: 'auth', textKey: 'share.cache_auth', updatedAt }
    case '':
      return { kind: 'stale', textKey: 'share.cache_stale', updatedAt }
    default:
      return { kind: 'failed', textKey: 'share.cache_failed', updatedAt }
  }
}

// The silent refresh polls at most three times inside a minute. The server
// marks `refreshing` only while a task is queued and due, or already running,
// so a directory that is merely past its TTL never generates a poll.
export const shareRefreshPollIntervalMS = 20_000
export const shareRefreshPollMaxAttempts = 3
export const shareRefreshPollWindowMS = 60_000

export type ShareRefreshPlan = {
  baseGeneration: number
  attempts: number
  startedAt: number
}

// startShareRefresh returns the plan for a stale page whose refresh is in
// flight, or null when there is nothing to wait for.
export function startShareRefresh(page: ShareDirPage, now: number): ShareRefreshPlan | null {
  if (page.stale !== true || page.refreshing !== true) return null
  return { baseGeneration: page.generation ?? 0, attempts: 0, startedAt: now }
}

export type ShareRefreshAction = 'apply' | 'stop' | 'wait'

// shareRefreshStep decides what one poll answer means. `apply` means the
// snapshot changed (a new generation) or the directory stopped being stale;
// `stop` means nothing more will arrive (the task is gone or backing off) or
// the budget is spent; `wait` schedules the next poll.
export function shareRefreshStep(
  plan: ShareRefreshPlan,
  page: ShareDirPage,
  now: number,
): { action: ShareRefreshAction; plan: ShareRefreshPlan } {
  const generation = page.generation ?? 0
  if (generation !== plan.baseGeneration || page.stale !== true) {
    return { action: 'apply', plan }
  }
  if (page.refreshing !== true) {
    return { action: 'stop', plan }
  }
  const next = { ...plan, attempts: plan.attempts + 1 }
  if (next.attempts >= shareRefreshPollMaxAttempts || now - plan.startedAt >= shareRefreshPollWindowMS) {
    return { action: 'stop', plan: next }
  }
  return { action: 'wait', plan: next }
}