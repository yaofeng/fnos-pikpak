// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'
import {
  enableMacDesktopChrome,
  installMacWindowDrag,
  isDragRegion,
  MAC_DRAG_DOUBLE_CLICK_MESSAGE,
  MAC_DRAG_MESSAGE,
} from './titlebar'

let cleanup: (() => void) | null = null
let postMessage: ReturnType<typeof vi.fn>

function dragRegion(): HTMLDivElement {
  const el = document.createElement('div')
  el.style.setProperty('--wails-draggable', 'drag')
  return el
}

function dispatch(target: EventTarget, type: string, init: MouseEventInit = {}): MouseEvent {
  const event = new MouseEvent(type, { bubbles: true, cancelable: true, ...init })
  target.dispatchEvent(event)
  return event
}

beforeEach(() => {
  document.body.innerHTML = ''
  postMessage = vi.fn()
  ;(window as any).webkit = { messageHandlers: { external: { postMessage } } }
})

afterEach(() => {
  cleanup?.()
  cleanup = null
  delete (window as any).webkit
  delete (window as any).__PIKPAK_DESKTOP__
  delete (window as any).__PIKPAK_PLATFORM__
  document.documentElement.classList.remove('mac-titlebar')
  document.body.innerHTML = ''
})

describe('isDragRegion', () => {
  test('recognises --wails-draggable: drag on an element and its descendants', () => {
    const region = dragRegion()
    const label = document.createElement('span')
    region.appendChild(label)
    document.body.appendChild(region)

    expect(isDragRegion(region)).toBe(true)
    expect(isDragRegion(label)).toBe(true)
  })

  test('rejects ordinary elements and explicit no-drag children', () => {
    const plain = document.createElement('button')
    document.body.appendChild(plain)
    expect(isDragRegion(plain)).toBe(false)

    const region = dragRegion()
    const control = document.createElement('button')
    control.style.setProperty('--wails-draggable', 'no-drag')
    region.appendChild(control)
    document.body.appendChild(region)
    expect(isDragRegion(control)).toBe(false)
  })
})

describe('installMacWindowDrag', () => {
  test('posts the Wails drag message once per drag gesture on a drag region', () => {
    const region = dragRegion()
    const label = document.createElement('span')
    region.appendChild(label)
    document.body.appendChild(region)
    cleanup = installMacWindowDrag()

    dispatch(label, 'mousedown', { button: 0, buttons: 1 })
    expect(postMessage).not.toHaveBeenCalled()
    dispatch(label, 'mousemove', { button: 0, buttons: 1 })
    expect(postMessage).toHaveBeenCalledTimes(1)
    expect(postMessage).toHaveBeenCalledWith(MAC_DRAG_MESSAGE)

    // Further moves during the same gesture do not start another drag.
    dispatch(label, 'mousemove', { button: 0, buttons: 1 })
    expect(postMessage).toHaveBeenCalledTimes(1)

    dispatch(label, 'mouseup', { button: 0, buttons: 0 })
    dispatch(label, 'mousedown', { button: 0, buttons: 1 })
    dispatch(label, 'mousemove', { button: 0, buttons: 1 })
    expect(postMessage).toHaveBeenCalledTimes(2)
  })

  test('ignores non-drag elements, non-left buttons and moves without a pressed button', () => {
    const plain = document.createElement('button')
    document.body.appendChild(plain)
    const region = dragRegion()
    document.body.appendChild(region)
    cleanup = installMacWindowDrag()

    dispatch(plain, 'mousedown', { button: 0, buttons: 1 })
    dispatch(plain, 'mousemove', { button: 0, buttons: 1 })

    dispatch(region, 'mousedown', { button: 2, buttons: 2 })
    dispatch(region, 'mousemove', { button: 2, buttons: 2 })

    dispatch(region, 'mousedown', { button: 0, buttons: 1 })
    dispatch(region, 'mousemove', { button: 0, buttons: 0 })
    dispatch(region, 'mousemove', { button: 0, buttons: 1 })

    expect(postMessage).not.toHaveBeenCalled()
  })

  test('double-clicking a drag region asks Wails for the system titlebar action', () => {
    const region = dragRegion()
    document.body.appendChild(region)
    const plain = document.createElement('button')
    document.body.appendChild(plain)
    cleanup = installMacWindowDrag()

    const doubleClick = dispatch(region, 'dblclick')
    expect(doubleClick.defaultPrevented).toBe(true)
    expect(postMessage).toHaveBeenCalledWith(MAC_DRAG_DOUBLE_CLICK_MESSAGE)

    postMessage.mockClear()
    const plainDoubleClick = dispatch(plain, 'dblclick')
    expect(plainDoubleClick.defaultPrevented).toBe(false)
    expect(postMessage).not.toHaveBeenCalled()
  })

  test('is a no-op without the WebKit message bridge and cleans up listeners', () => {
    delete (window as any).webkit
    cleanup = installMacWindowDrag()
    const region = dragRegion()
    document.body.appendChild(region)
    dispatch(region, 'mousedown', { button: 0, buttons: 1 })
    dispatch(region, 'mousemove', { button: 0, buttons: 1 })

    ;(window as any).webkit = { messageHandlers: { external: { postMessage } } }
    const stop = installMacWindowDrag()
    stop()
    dispatch(region, 'mousedown', { button: 0, buttons: 1 })
    dispatch(region, 'mousemove', { button: 0, buttons: 1 })
    expect(postMessage).not.toHaveBeenCalled()
  })
})

describe('enableMacDesktopChrome', () => {
  test('adds the hidden-titlebar layout class and drag bridge only on macOS desktop', () => {
    ;(window as any).__PIKPAK_DESKTOP__ = true
    ;(window as any).__PIKPAK_PLATFORM__ = 'darwin'
    cleanup = enableMacDesktopChrome()
    expect(document.documentElement.classList.contains('mac-titlebar')).toBe(true)

    const region = dragRegion()
    document.body.appendChild(region)
    dispatch(region, 'mousedown', { button: 0, buttons: 1 })
    dispatch(region, 'mousemove', { button: 0, buttons: 1 })
    expect(postMessage).toHaveBeenCalledWith(MAC_DRAG_MESSAGE)

    cleanup()
    cleanup = null
    expect(document.documentElement.classList.contains('mac-titlebar')).toBe(false)

    postMessage.mockClear()
    ;(window as any).__PIKPAK_PLATFORM__ = 'windows'
    cleanup = enableMacDesktopChrome()
    expect(document.documentElement.classList.contains('mac-titlebar')).toBe(false)
    dispatch(region, 'mousedown', { button: 0, buttons: 1 })
    dispatch(region, 'mousemove', { button: 0, buttons: 1 })
    expect(postMessage).not.toHaveBeenCalled()
  })
})