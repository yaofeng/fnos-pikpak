import { afterEach, describe, expect, test } from 'vitest'
import { ApiError } from './api'
import { shareRequest, seedShareSession } from './shareSession'
import { getToasts, resetToasts } from './toast'

const realFetch = globalThis.fetch

afterEach(() => {
  globalThis.fetch = realFetch
  resetToasts()
})

describe('shareRequest', () => {
  test('reseed the session and retries the request once', async () => {
    const asked: string[] = []
    globalThis.fetch = (async (input: RequestInfo | URL) => {
      asked.push(String(input))
      return new Response('{}', { status: 200, headers: { 'Content-Type': 'application/json' } })
    }) as typeof fetch
    const modes: boolean[] = []
    const got = await shareRequest('S1', async (quiet) => {
      modes.push(quiet)
      if (modes.length === 1) throw new ApiError(400, 'share_session_missing', '分享会话已过期', '400')
      return 'done'
    })
    expect(got).toBe('done')
    // The first attempt is quiet, the retry is not; one reseed happened.
    expect(modes).toEqual([true, false])
    expect(asked).toHaveLength(1)
    expect(asked[0]).toContain('share?share_id=S1')
    expect(getToasts()).toHaveLength(0)
  })

  test('reports any other failure and does not retry', async () => {
    globalThis.fetch = (async () =>
      new Response('{}', { status: 200, headers: { 'Content-Type': 'application/json' } })) as typeof fetch
    let calls = 0
    const err = await shareRequest('S1', async () => {
      calls++
      throw new ApiError(502, 'upstream_failed', '上游失败', '502')
    }).catch((e) => e)
    expect(err).toBeInstanceOf(ApiError)
    expect(calls).toBe(1)
    expect(getToasts()).toHaveLength(1)
  })
})

describe('seedShareSession', () => {
  test('opens the share by id', async () => {
    const asked: string[] = []
    globalThis.fetch = (async (input: RequestInfo | URL) => {
      asked.push(String(input))
      return new Response('{}', { status: 200, headers: { 'Content-Type': 'application/json' } })
    }) as typeof fetch
    await seedShareSession('S 1')
    expect(asked[0]).toContain('share?share_id=S%201')
  })
})