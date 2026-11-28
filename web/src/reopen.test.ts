import { describe, expect, test } from 'vitest'
import { reopenKey, shouldSkipReopen } from './reopen'

describe('reopenKey', () => {
  test('joins parts with | and blank for undefined', () => {
    expect(reopenKey(['a', 1, undefined])).toBe('a|1|')
  })
})

describe('shouldSkipReopen', () => {
  test('skips only when the key is unchanged', () => {
    expect(shouldSkipReopen(null, 'a')).toBe(false)
    expect(shouldSkipReopen('a', 'a')).toBe(true)
    expect(shouldSkipReopen('a', 'b')).toBe(false)
  })
})
