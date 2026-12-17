import { afterEach, describe, expect, test, vi } from 'vitest'
import { confirmAction, promptAction, setDialogHost, type DialogRequest } from './dialog'

afterEach(() => {
  setDialogHost(null)
  vi.unstubAllGlobals()
})

describe('dialog helpers', () => {
  test('web mode delegates to native confirm and prompt', async () => {
    const confirm = vi.fn(() => true)
    const prompt = vi.fn(() => 'typed')
    vi.stubGlobal('window', { confirm, prompt, location: { pathname: '/' } })
    expect(await confirmAction('sure?')).toBe(true)
    expect(confirm).toHaveBeenCalledWith('sure?')
    expect(await promptAction('name?', 'def')).toBe('typed')
    expect(prompt).toHaveBeenCalledWith('name?', 'def')
  })

  test('desktop mode resolves through the mounted dialog host', async () => {
    vi.stubGlobal('window', { __PIKPAK_DESKTOP__: true, location: { pathname: '/p/abc/' } })
    const seen: DialogRequest[] = []
    setDialogHost((req) => {
      seen.push(req)
      if (req.kind === 'confirm') req.resolve(true)
      else req.resolve('typed')
    })
    expect(await confirmAction('delete?')).toBe(true)
    expect(await promptAction('name?', 'def')).toBe('typed')
    expect(seen[0].kind).toBe('confirm')
    expect(seen[1].kind).toBe('prompt')
    if (seen[1].kind === 'prompt') {
      expect(seen[1].message).toBe('name?')
      expect(seen[1].defaultValue).toBe('def')
    }
  })

  test('desktop mode never calls native dialogs', async () => {
    const confirm = vi.fn(() => true)
    const prompt = vi.fn(() => 'typed')
    vi.stubGlobal('window', {
      __PIKPAK_DESKTOP__: true,
      confirm,
      prompt,
      location: { pathname: '/p/abc/' },
    })
    setDialogHost((req) => {
      if (req.kind === 'confirm') req.resolve(false)
      else req.resolve(null)
    })
    expect(await confirmAction('x')).toBe(false)
    expect(await promptAction('y')).toBeNull()
    expect(confirm).not.toHaveBeenCalled()
    expect(prompt).not.toHaveBeenCalled()
  })
})
