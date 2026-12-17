// A tiny toast store. API failures call notifyError from one place (api.ts),
// so every page reports them the same way instead of each keeping its own
// error string. Every notification also lands in a session-long message
// history (the MessageCenter panel reads it), deduped by message+kind.
export type ToastKind = 'info' | 'warn' | 'error'

// How long a toast stays up: errors wait for the user, everything else clears
// itself so routine confirmations do not pile up.
export const toastAutoCloseMs = 5000

export function autoDismissMs(kind: ToastKind): number {
  return kind === 'error' ? 0 : toastAutoCloseMs
}

export type Toast = {
  id: number
  message: string
  detail?: string
  kind: ToastKind
}

export type Message = {
  id: number
  message: string
  detail?: string
  kind: ToastKind
  at: number
  count: number
  seen: boolean
}

const maxToasts = 5
const maxMessages = 200

const now = Date.now

let toasts: Toast[] = []
let history: Message[] = []
let nextId = 1
const listeners = new Set<() => void>()

function emit() {
  for (const fn of listeners) fn()
}

export function getToasts(): Toast[] {
  return toasts
}

export function subscribeToasts(fn: () => void): () => void {
  listeners.add(fn)
  return () => {
    listeners.delete(fn)
  }
}

// One notification, one history entry. Repeating the same message+kind
// refreshes that entry in place — new timestamp, count++, unread again —
// so a polling page's repeated failure stays one line that shows how many
// times it happened. A different message or kind appends a new entry.
function recordHistory(message: string, kind: ToastKind, detail: string | undefined) {
  const found = history.find((m) => m.message === message && m.kind === kind)
  if (found) {
    found.at = now()
    found.count++
    found.seen = false
    found.detail = detail ?? found.detail
    return
  }
  const entry: Message = { id: nextId++, message, detail, kind, at: now(), count: 1, seen: false }
  history = [...history, entry]
  if (history.length > maxMessages) {
    // Drop the entry with the oldest timestamp. Entries usually sit in time
    // order, so this is the head; a refreshed entry may be anywhere.
    let oldest = 0
    for (let i = 1; i < history.length; i++) {
      if (history[i].at < history[oldest].at) oldest = i
    }
    history = history.filter((_, i) => i !== oldest)
  }
}

export function notify(message: string, kind: ToastKind = 'error', detail?: string): number {
  recordHistory(message, kind, detail)
  const newest = toasts[toasts.length - 1]
  if (newest && newest.message === message) {
    // Polling pages re-send the same failure every couple of seconds; refresh
    // the existing toast rather than stacking copies.
    newest.detail = detail ?? newest.detail
    newest.kind = kind
    emit()
    return newest.id
  }
  const toast: Toast = { id: nextId++, message, detail, kind }
  toasts = [...toasts, toast].slice(-maxToasts)
  emit()
  return toast.id
}

export function notifyError(message: string, detail?: string): number {
  return notify(message, 'error', detail)
}

export function getHistory(): Message[] {
  return history
}

export function deleteMessage(id: number) {
  const before = history.length
  history = history.filter((m) => m.id !== id)
  if (history.length !== before) emit()
}

export function clearMessages() {
  history = []
  emit()
}

export function markAllSeen() {
  let changed = false
  for (const m of history) {
    if (!m.seen) {
      m.seen = true
      changed = true
    }
  }
  if (changed) emit()
}

export function unreadCount(): number {
  let n = 0
  for (const m of history) if (!m.seen) n++
  return n
}

export function dismiss(id: number) {
  const before = toasts.length
  toasts = toasts.filter((t) => t.id !== id)
  if (toasts.length !== before) emit()
}

// Desktop auth failures arrive as error toasts that never auto-dismiss. Once
// the user reconnects with a fresh token they are stale, so clear them while
// leaving unrelated errors and the message history intact.
const desktopAuthCodes = [
  'token_required',
  'invalid_token',
  'token_expired',
  'token_revoked',
  'user_inactive',
]

function isDesktopAuthToast(t: Toast): boolean {
  if (!t.detail) return false
  return desktopAuthCodes.some((code) => t.detail!.includes(code))
}

export function clearAuthToasts() {
  const next = toasts.filter((t) => !isDesktopAuthToast(t))
  if (next.length !== toasts.length) {
    toasts = next
    emit()
  }
}

export function resetToasts() {
  toasts = []
  history = []
  emit()
}
