import { describe, expect, test } from 'vitest'
import {
  shareCacheNotice,
  shareRefreshPollIntervalMS,
  shareRefreshPollMaxAttempts,
  shareRefreshPollWindowMS,
  shareRefreshStep,
  startShareRefresh,
  type ShareRefreshPlan,
} from './shareStale'
import type { ShareDirPage } from './shares'

const page = (over: Partial<ShareDirPage> = {}): ShareDirPage => ({
  items: [],
  next_page_token: '',
  ...over,
})

describe('shareCacheNotice', () => {
  test('a fresh directory has no notice', () => {
    expect(shareCacheNotice(page({ stale: false, fetched_at: 'T1' }))).toBeNull()
  })

  test('a stale directory says the data may be out of date', () => {
    expect(shareCacheNotice(page({ stale: true, fetched_at: 'T1' }))).toEqual({
      kind: 'stale',
      textKey: 'share.cache_stale',
      updatedAt: 'T1',
    })
  })

  test('an unavailable share says the source is gone', () => {
    expect(shareCacheNotice(page({ stale: true, error_kind: 'unavailable' }))?.kind).toBe('removed')
  })

  test('an auth failure pauses automatic refreshes', () => {
    expect(shareCacheNotice(page({ stale: true, error_kind: 'auth' }))?.kind).toBe('auth')
  })

  test('a network or server failure says the refresh failed', () => {
    for (const kind of ['network', 'rate_limited', 'server', 'other']) {
      expect(shareCacheNotice(page({ stale: true, error_kind: kind }))?.kind).toBe('failed')
    }
  })

  test('a failure on an otherwise fresh row still surfaces', () => {
    expect(shareCacheNotice(page({ stale: false, error_kind: 'server' }))?.kind).toBe('failed')
  })
})

describe('startShareRefresh', () => {
  test('a stale directory with an active task starts the bounded poll', () => {
    expect(startShareRefresh(page({ stale: true, refreshing: true, generation: 7 }), 1000)).toEqual({
      baseGeneration: 7,
      attempts: 0,
      startedAt: 1000,
    })
  })

  test('a stale directory with no task does not poll', () => {
    expect(startShareRefresh(page({ stale: true, refreshing: false, generation: 7 }), 1000)).toBeNull()
  })

  test('a fresh directory does not poll even if a task runs', () => {
    expect(startShareRefresh(page({ stale: false, refreshing: true }), 1000)).toBeNull()
  })
})

describe('shareRefreshStep', () => {
  const plan = (over: Partial<ShareRefreshPlan> = {}): ShareRefreshPlan => ({
    baseGeneration: 7,
    attempts: 0,
    startedAt: 0,
    ...over,
  })

  test('a new generation is applied once', () => {
    expect(shareRefreshStep(plan(), page({ stale: true, refreshing: true, generation: 8 }), 20_000).action).toBe(
      'apply',
    )
  })

  test('a calibration that found no change still ends the stale state', () => {
    expect(shareRefreshStep(plan(), page({ stale: false, generation: 7 }), 20_000).action).toBe('apply')
  })

  test('a failed task that is backing off stops the poll without applying rows', () => {
    const step = shareRefreshStep(
      plan(),
      page({ stale: true, refreshing: false, generation: 7, error_kind: 'server' }),
      20_000,
    )
    expect(step.action).toBe('stop')
  })

  test('waiting is allowed while attempts and the window remain', () => {
    const first = shareRefreshStep(plan(), page({ stale: true, refreshing: true, generation: 7 }), 20_000)
    expect(first.action).toBe('wait')
    expect(first.plan.attempts).toBe(1)
    const second = shareRefreshStep(first.plan, page({ stale: true, refreshing: true, generation: 7 }), 40_000)
    expect(second.action).toBe('wait')
    expect(second.plan.attempts).toBe(2)
  })

  test('the third unanswered poll stops: the budget is three checks in a minute', () => {
    const third = shareRefreshStep(
      plan({ attempts: 2 }),
      page({ stale: true, refreshing: true, generation: 7 }),
      60_000,
    )
    expect(third.action).toBe('stop')
    expect(third.plan.attempts).toBe(3)
    expect(shareRefreshPollMaxAttempts).toBe(3)
    expect(shareRefreshPollIntervalMS * shareRefreshPollMaxAttempts).toBe(shareRefreshPollWindowMS)
  })
})