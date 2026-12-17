import { isDesktop } from './desktop'

// DialogRequest is a pending confirm/prompt shown by DialogHost when the page
// runs inside the desktop WebView, where native window.confirm/window.prompt
// are not implemented by Wails' WKWebView delegate.
export type DialogRequest =
  | { kind: 'confirm'; message: string; resolve: (value: boolean) => void }
  | { kind: 'prompt'; message: string; defaultValue: string; resolve: (value: string | null) => void }

type Listener = (req: DialogRequest) => void

let listener: Listener | null = null

export function setDialogHost(fn: Listener | null) {
  listener = fn
}

export function confirmAction(message: string): Promise<boolean> {
  if (!isDesktop()) {
    if (typeof window === 'undefined') return Promise.resolve(false)
    return Promise.resolve(window.confirm(message))
  }
  if (!listener) return Promise.resolve(false)
  return new Promise((resolve) => listener!({ kind: 'confirm', message, resolve }))
}

export function promptAction(message: string, defaultValue = ''): Promise<string | null> {
  if (!isDesktop()) {
    if (typeof window === 'undefined') return Promise.resolve(null)
    return Promise.resolve(window.prompt(message, defaultValue))
  }
  if (!listener) return Promise.resolve(null)
  return new Promise((resolve) => listener!({ kind: 'prompt', message, defaultValue, resolve }))
}