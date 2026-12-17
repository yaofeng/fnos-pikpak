import { describe, expect, test } from 'vitest'
import {
  autoDismissMs,
  clearAuthToasts,
  clearMessages,
  deleteMessage,
  dismiss,
  getHistory,
  getToasts,
  markAllSeen,
  notify,
  notifyError,
  resetToasts,
  subscribeToasts,
  unreadCount,
} from './toast'

describe('toast store', () => {
  test('adds a toast with the message and detail', () => {
    resetToasts()
    const id = notifyError('授权已失效', '401 pikpak_reauth_required: expired')
    const items = getToasts()
    expect(items).toHaveLength(1)
    expect(items[0].message).toBe('授权已失效')
    expect(items[0].detail).toContain('expired')
    dismiss(id)
    expect(getToasts()).toHaveLength(0)
  })

  test('a repeated error replaces the newest toast instead of stacking', () => {
    // The transfer and task pages poll every couple of seconds; without this
    // one broken account would bury the screen in identical toasts.
    resetToasts()
    notifyError('保存设置失败')
    notifyError('保存设置失败')
    const items = getToasts()
    expect(items).toHaveLength(1)
    expect(items[0].message).toBe('保存设置失败')
  })

  test('keeps the newest five toasts', () => {
    resetToasts()
    for (let i = 0; i < 7; i++) notifyError(`错误 ${i}`)
    const messages = getToasts().map((t) => t.message)
    expect(messages).toEqual(['错误 2', '错误 3', '错误 4', '错误 5', '错误 6'])
  })

  test('notifies subscribers on change', () => {
    resetToasts()
    let seen = 0
    const off = subscribeToasts(() => {
      seen++
    })
    notifyError('x')
    dismiss(getToasts()[0].id)
    off()
    notifyError('y')
    expect(seen).toBe(2)
  })
})

describe('auto dismiss', () => {
  test('only info and warn auto-dismiss', () => {
    expect(autoDismissMs('error')).toBe(0)
    expect(autoDismissMs('info')).toBe(5000)
    expect(autoDismissMs('warn')).toBe(5000)
  })
})

describe('message history', () => {
  test('notify defaults to error kind and records history', () => {
    resetToasts()
    notify('x')
    const history = getHistory()
    expect(history).toHaveLength(1)
    expect(history[0].message).toBe('x')
    expect(history[0].kind).toBe('error')
    expect(history[0].count).toBe(1)
    expect(history[0].seen).toBe(false)
    expect(history[0].at).toBeGreaterThan(0)
  })

  test('repeated messages refresh one history entry and re-flag unread', () => {
    resetToasts()
    notify('x')
    markAllSeen()
    expect(unreadCount()).toBe(0)
    notify('x')
    const history = getHistory()
    expect(history).toHaveLength(1)
    expect(history[0].count).toBe(2)
    expect(history[0].seen).toBe(false)
    expect(unreadCount()).toBe(1)
  })

  test('different kinds with the same text are separate entries', () => {
    resetToasts()
    notify('done', 'info')
    notify('done', 'error')
    const history = getHistory()
    expect(history).toHaveLength(2)
    expect(history.map((m) => m.kind)).toEqual(['info', 'error'])
  })

  test('records warn and info history without deduping across kinds', () => {
    resetToasts()
    notify('same line', 'info')
    notify('same line', 'warn')
    expect(getHistory().length).toBe(2)
  })

  test('history keeps the newest 200', () => {
    resetToasts()
    for (let i = 0; i < 205; i++) notify(`消息 ${i}`)
    const history = getHistory()
    expect(history).toHaveLength(200)
    expect(history[0].message).toBe('消息 5')
    expect(history[history.length - 1].message).toBe('消息 204')
  })

  test('deleteMessage / clearMessages / markAllSeen behave', () => {
    resetToasts()
    notify('a')
    notify('b')
    expect(unreadCount()).toBe(2)
    markAllSeen()
    expect(unreadCount()).toBe(0)
    const first = getHistory()[0]
    deleteMessage(first.id)
    const rest = getHistory()
    expect(rest).toHaveLength(1)
    expect(rest[0].message).toBe('b')
    clearMessages()
    expect(getHistory()).toHaveLength(0)
    expect(unreadCount()).toBe(0)
  })

  test('resetToasts clears history too', () => {
    resetToasts()
    notify('x')
    expect(getHistory()).toHaveLength(1)
    resetToasts()
    expect(getHistory()).toHaveLength(0)
    expect(unreadCount()).toBe(0)
  })
})

describe('auth toast cleanup', () => {
  test('clearing auth toasts drops only desktop auth errors', () => {
    resetToasts()
    notifyError('设备令牌已撤销', '401 token_revoked: revoked')
    notifyError('保存设置失败', '500 internal: boom')
    notifyError('飞牛用户不可用', '403 user_inactive: inactive')
    clearAuthToasts()
    const left = getToasts()
    expect(left).toHaveLength(1)
    expect(left[0].message).toBe('保存设置失败')
    expect(getHistory()).toHaveLength(3)
  })
})
