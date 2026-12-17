import { describe, expect, test } from 'vitest'
import { EXPIRY_WARN_DAYS, daysUntilExpiry, tokenState } from './desktopTokens'

describe('desktop token expiry helpers', () => {
  const now = new Date('2026-12-17T00:00:00Z')

  test('14-day warning boundary', () => {
    expect(EXPIRY_WARN_DAYS).toBe(14)
    expect(tokenState('2026-12-31T00:00:00Z', now)).toBe('expiring')
    expect(tokenState('2027-01-01T00:00:00Z', now)).toBe('active')
    expect(daysUntilExpiry('2026-12-31T00:00:00Z', now)).toBe(14)
  })

  test('expired at and after the expiry instant', () => {
    expect(tokenState('2026-12-17T00:00:00Z', now)).toBe('expired')
    expect(tokenState('not-a-date', now)).toBe('expired')
  })
})