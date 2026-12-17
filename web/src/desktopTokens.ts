export type DesktopToken = {
  id: string
  name: string
  scope: string
  created_at: string
  expires_at: string
  last_used_at: string
  last_used_ip: string
  last_used_ua: string
}

export type CreatedDesktopToken = DesktopToken & { token: string }

export type TokenState = 'active' | 'expiring' | 'expired'

export const EXPIRY_WARN_DAYS = 14

export function daysUntilExpiry(expiresAt: string, now: Date): number {
  const exp = Date.parse(expiresAt)
  if (Number.isNaN(exp)) return NaN
  return Math.ceil((exp - now.getTime()) / 86400000)
}

export function tokenState(expiresAt: string, now: Date): TokenState {
  const exp = Date.parse(expiresAt)
  if (Number.isNaN(exp) || now.getTime() >= exp) return 'expired'
  const days = daysUntilExpiry(expiresAt, now)
  if (days <= EXPIRY_WARN_DAYS) return 'expiring'
  return 'active'
}