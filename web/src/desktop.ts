import { basePath } from './basePath'

// The event api.ts dispatches when the desktop local proxy reports that the
// device token is missing, invalid, expired, revoked, or the fnOS user is
// inactive. DesktopGate listens and returns to the connect screen.
export const DESKTOP_AUTH_EVENT = 'pikpak:desktop-auth-required'

export const DESKTOP_AUTH_CODES: readonly string[] = [
  'token_required',
  'invalid_token',
  'token_expired',
  'token_revoked',
  'user_inactive',
]

export function isDesktop(): boolean {
  return typeof window !== 'undefined' && (window as any).__PIKPAK_DESKTOP__ === true
}

// desktopPlatform is the GOOS the desktop binary was built for, injected by
// the local server bootstrap. Older builds omit it and report ''.
export function desktopPlatform(): string {
  if (typeof window === 'undefined') return ''
  const platform = (window as any).__PIKPAK_PLATFORM__
  return typeof platform === 'string' ? platform : ''
}

// isMacDesktop reports the Wails macOS shell, whose window hides the native
// title bar so the React shell draws a unified top bar beside the traffic
// lights. Windows keeps the system title bar.
export function isMacDesktop(): boolean {
  return isDesktop() && desktopPlatform() === 'darwin'
}

export function clientVersion(): string {
  if (typeof window === 'undefined') return ''
  const v = (window as any).__PIKPAK_CLIENT_VERSION__
  return typeof v === 'string' ? v : ''
}

export function isDesktopAuthError(code: string): boolean {
  return DESKTOP_AUTH_CODES.includes(code)
}

export type DesktopStatus = {
  configured: boolean
  server_url: string
  client_version: string
  api_version?: number
}

export type ClientTokenInfo = {
  id: string
  name: string
  scope: string
  created_at: string
  expires_at: string
}

export type ConnectResult = {
  server_url: string
  server_version: string
  api_version: number
  token: ClientTokenInfo
}

export type UpdateResult = {
  available: boolean
  current: string
  latest?: string
  notes?: string
  download_url?: string
  reason?: string
}

export class ClientError extends Error {
  code: string

  constructor(code: string, message: string) {
    super(message)
    this.name = 'ClientError'
    this.code = code
  }
}

export function isValidServerURL(raw: string): boolean {
  const s = raw.trim()
  if (!s) return false
  // new URL normalizes ".." out of the path, so reject it on the raw text.
  const withoutScheme = s.replace(/^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//, '')
  const pathPart = withoutScheme.split(/[?#]/)[0]
  if (pathPart.split('/').some((seg) => seg === '..' || seg === '.')) return false
  let u: URL
  try {
    u = new URL(s)
  } catch {
    return false
  }
  if (u.protocol !== 'http:' && u.protocol !== 'https:') return false
  if (u.username || u.password) return false
  if (u.search || u.hash) return false
  if (!u.hostname) return false
  return true
}

export function normalizeServerURL(raw: string): string {
  const u = new URL(raw.trim())
  const path = u.pathname.replace(/\/+$/, '')
  if (!path) return `${u.protocol}//${u.host}`
  return `${u.protocol}//${u.host}${path}`
}

export function pickerMode(hostAvailableNow: boolean): 'server' | 'fnos' | 'dev-prompt' {
  if (isDesktop()) return 'server'
  return hostAvailableNow ? 'fnos' : 'dev-prompt'
}

async function localRequest<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(`${basePath}/__client/${path.replace(/^\/+/, '')}`, {
    ...init,
    credentials: 'same-origin',
    headers: { 'Content-Type': 'application/json', ...(init?.headers ?? {}) },
  })
  const text = await res.text()
  let body: any
  try {
    body = text ? JSON.parse(text) : undefined
  } catch {
    body = undefined
  }
  if (!res.ok) {
    const code: string = body?.error?.code ?? 'http_error'
    const message: string = body?.error?.message ?? res.statusText
    throw new ClientError(code, message)
  }
  if (body === undefined) {
    throw new ClientError('http_error', res.statusText || 'invalid response')
  }
  return body as T
}

export function desktopStatus(): Promise<DesktopStatus> {
  return localRequest<DesktopStatus>('status')
}

export function desktopConnect(serverURL: string, token: string): Promise<ConnectResult> {
  return localRequest<ConnectResult>('connect', {
    method: 'POST',
    body: JSON.stringify({ server_url: serverURL, token }),
  })
}

export function desktopDisconnect(): Promise<void> {
  return localRequest<void>('disconnect', { method: 'POST', body: '{}' })
}

export function checkForUpdate(): Promise<UpdateResult> {
  return localRequest<UpdateResult>('update/check', { method: 'POST', body: '{}' })
}

export function openUpdateDownload(): Promise<void> {
  return localRequest<void>('open-update', { method: 'POST', body: '{}' })
}

export function openExternalURL(url: string): Promise<void> {
  return localRequest<void>('open-url', { method: 'POST', body: JSON.stringify({ url }) })
}