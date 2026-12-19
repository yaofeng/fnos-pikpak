import { afterEach, describe, expect, test, vi } from 'vitest'
import { basePathFromPathname } from './basePath'
import { desktopPlatform, isDesktopAuthError, isMacDesktop, isValidServerURL, normalizeServerURL, pickerMode } from './desktop'
import { tokenState, daysUntilExpiry } from './desktopTokens'

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('basePathFromPathname', () => {
  test('gateway and desktop prefixes both resolve without a trailing slash', () => {
    expect(basePathFromPathname('/app/pikpak/')).toBe('/app/pikpak')
    expect(basePathFromPathname('/p/abcdef0123456789/')).toBe('/p/abcdef0123456789')
    expect(basePathFromPathname('/p/abcdef0123456789/index.html')).toBe('/p/abcdef0123456789')
    expect(basePathFromPathname('/')).toBe('')
  })
})

describe('server url validation', () => {
  test('accepts http/https base URLs and normalizes the trailing slash', () => {
    expect(isValidServerURL('http://192.168.1.10:8788')).toBe(true)
    expect(isValidServerURL('https://pikpak.example.com/')).toBe(true)
    expect(normalizeServerURL('https://pikpak.example.com/')).toBe('https://pikpak.example.com')
    expect(normalizeServerURL('http://nas:8788/base/')).toBe('http://nas:8788/base')
  })
  test('rejects other schemes, credentials, query and fragment', () => {
    for (const bad of ['ftp://nas:8788', 'http://user:pw@nas:8788', 'http://nas:8788?x=1', 'http://nas:8788/#/files', '', 'nas:8788']) {
      expect(isValidServerURL(bad)).toBe(false)
    }
  })
})

describe('desktop auth errors and pickers', () => {
  test('desktop auth codes are recognised', () => {
    expect(isDesktopAuthError('token_revoked')).toBe(true)
    expect(isDesktopAuthError('user_inactive')).toBe(true)
    expect(isDesktopAuthError('not_found')).toBe(false)
  })
  test('desktop always uses the server browser, never window.prompt', () => {
    vi.stubGlobal('window', { __PIKPAK_DESKTOP__: true, location: { pathname: '/p/abc/' } })
    expect(pickerMode(true)).toBe('server')
    expect(pickerMode(false)).toBe('server')
  })
  test('web mode prefers fnos and falls back to the dev prompt', () => {
    vi.stubGlobal('window', { location: { pathname: '/app/pikpak/' } })
    expect(pickerMode(true)).toBe('fnos')
    expect(pickerMode(false)).toBe('dev-prompt')
  })
})

describe('desktop platform', () => {
  test('reads the platform injected by the desktop bootstrap', () => {
    vi.stubGlobal('window', { __PIKPAK_DESKTOP__: true, __PIKPAK_PLATFORM__: 'darwin', location: { pathname: '/p/abc/' } })
    expect(desktopPlatform()).toBe('darwin')
    expect(isMacDesktop()).toBe(true)
  })
  test('Windows keeps the system title bar and the web is never macOS desktop', () => {
    vi.stubGlobal('window', { __PIKPAK_DESKTOP__: true, __PIKPAK_PLATFORM__: 'windows', location: { pathname: '/p/abc/' } })
    expect(desktopPlatform()).toBe('windows')
    expect(isMacDesktop()).toBe(false)
    vi.stubGlobal('window', { __PIKPAK_PLATFORM__: 'darwin', location: { pathname: '/app/pikpak/' } })
    expect(isMacDesktop()).toBe(false)
  })
  test('a missing platform is reported as empty', () => {
    vi.stubGlobal('window', { __PIKPAK_DESKTOP__: true })
    expect(desktopPlatform()).toBe('')
    expect(isMacDesktop()).toBe(false)
  })
})

describe('token state', () => {
  const now = new Date('2026-12-17T00:00:00Z')
  test('active / expiring within 14 days / expired', () => {
    expect(tokenState('2027-02-01T00:00:00Z', now)).toBe('active')
    expect(tokenState('2026-12-30T00:00:00Z', now)).toBe('expiring')
    expect(tokenState('2026-12-16T00:00:00Z', now)).toBe('expired')
    expect(daysUntilExpiry('2026-12-30T00:00:00Z', now)).toBe(13)
  })
  test('unparseable dates count as expired', () => {
    expect(tokenState('', now)).toBe('expired')
  })
})