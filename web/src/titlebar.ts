import { isMacDesktop } from './desktop'

// macOS desktop windows hide the native title bar through Wails'
// MacTitleBarHiddenInsetUnified preset, so the page owns the drag surface.
// Wails' own runtime.js normally implements --wails-draggable, but this app
// is served from its local HTTP server rather than the Wails asset bridge;
// the native side still listens for the same reserved messages on the WebKit
// "external" handler, so post them directly when a drag gesture starts in a
// --wails-draggable: drag region.

export const MAC_DRAG_MESSAGE = 'wails:drag'
export const MAC_DRAG_DOUBLE_CLICK_MESSAGE = 'wails:drag:doubleclick'

type MessageBridge = { postMessage(message: string): void }

function webkitBridge(): MessageBridge | null {
  if (typeof window === 'undefined') return null
  const bridge = (window as any).webkit?.messageHandlers?.external
  return bridge && typeof bridge.postMessage === 'function' ? bridge : null
}

// isDragRegion mirrors Wails' runtime check for --wails-draggable. Walking
// ancestors covers jsdom, where custom properties do not inherit through
// getComputedStyle; in a real browser an inherited value is found at once.
export function isDragRegion(target: EventTarget | null): boolean {
  if (typeof window === 'undefined' || typeof Element === 'undefined' || !(target instanceof Element)) return false
  for (let node: Element | null = target; node; node = node.parentElement) {
    const value = window.getComputedStyle(node).getPropertyValue('--wails-draggable').trim()
    if (value === 'drag') return true
    if (value !== '') return false
  }
  return false
}

// installMacWindowDrag wires native window dragging and titlebar double-click
// for the macOS desktop shell. It returns a cleanup function and is a no-op
// when the WebKit message bridge is absent (plain browser, Windows).
export function installMacWindowDrag(): () => void {
  const bridge = webkitBridge()
  if (!bridge) return () => {}
  let canDrag = false
  let dragging = false

  const onMouseDown = (e: MouseEvent) => {
    dragging = false
    canDrag = e.button === 0 && isDragRegion(e.target)
  }
  const onMouseMove = (e: MouseEvent) => {
    if (!canDrag || dragging) return
    if ((e.buttons & 1) === 0) {
      canDrag = false
      return
    }
    dragging = true
    bridge.postMessage(MAC_DRAG_MESSAGE)
  }
  const onMouseUp = () => {
    canDrag = false
    dragging = false
  }
  const onDoubleClick = (e: MouseEvent) => {
    if (!isDragRegion(e.target)) return
    e.preventDefault()
    bridge.postMessage(MAC_DRAG_DOUBLE_CLICK_MESSAGE)
  }

  window.addEventListener('mousedown', onMouseDown, true)
  window.addEventListener('mousemove', onMouseMove, true)
  window.addEventListener('mouseup', onMouseUp, true)
  window.addEventListener('dblclick', onDoubleClick, true)
  return () => {
    window.removeEventListener('mousedown', onMouseDown, true)
    window.removeEventListener('mousemove', onMouseMove, true)
    window.removeEventListener('mouseup', onMouseUp, true)
    window.removeEventListener('dblclick', onDoubleClick, true)
  }
}

// enableMacDesktopChrome turns on the hidden-titlebar layout class and drag
// bridge for the macOS desktop shell, and is a no-op everywhere else.
export function enableMacDesktopChrome(): () => void {
  if (!isMacDesktop()) return () => {}
  document.documentElement.classList.add('mac-titlebar')
  const stopDrag = installMacWindowDrag()
  return () => {
    stopDrag()
    document.documentElement.classList.remove('mac-titlebar')
  }
}
