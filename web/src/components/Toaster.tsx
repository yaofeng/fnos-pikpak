import { useCallback, useEffect, useRef, useState } from 'react'
import { getLang, makeT } from '../i18n'
import { autoDismissMs, dismiss, getToasts, subscribeToasts, type Toast } from '../toast'
import { CloseIcon } from './icons'

// Toaster renders every notification raised through toast.ts. The short
// message is translated copy; 详情 opens the raw detail, which is what a
// report needs when the friendly line is not enough. Closing (button or the
// auto-dismiss timer) is two-phase: the toast first gets the `out` class so
// the slide-out animation plays, then leaves the store after that window.
const exitMs = 200

export default function Toaster() {
  const [items, setItems] = useState<Toast[]>(getToasts)
  const [leaving, setLeaving] = useState<Set<number>>(new Set())
  const [open, setOpen] = useState<number | null>(null)
  const exitTimers = useRef(new Map<number, ReturnType<typeof setTimeout>>())
  const t = makeT(getLang())

  useEffect(() => subscribeToasts(() => setItems([...getToasts()])), [])

  // Mark the toast leaving (plays the exit animation) and remove it from the
  // store once the animation window has passed. The pending-timer map makes
  // close a no-op for a toast that is already on its way out, so the button
  // and the auto-dismiss timer can never double-schedule an exit.
  const close = useCallback((id: number) => {
    if (exitTimers.current.has(id)) return
    setLeaving((prev) => new Set(prev).add(id))
    exitTimers.current.set(
      id,
      setTimeout(() => {
        exitTimers.current.delete(id)
        dismiss(id)
        setLeaving((prev) => {
          if (!prev.has(id)) return prev
          const next = new Set(prev)
          next.delete(id)
          return next
        })
      }, exitMs),
    )
  }, [])

  // Clear an exit animation still pending when the Toaster unmounts.
  useEffect(
    () => () => {
      for (const timer of exitTimers.current.values()) clearTimeout(timer)
      exitTimers.current.clear()
    },
    [],
  )

  // Only auto-dismissing kinds get a timer; errors stay until the user closes
  // them (autoDismissMs returns 0 for them).
  useEffect(() => {
    const timers = items
      .filter((toast) => autoDismissMs(toast.kind) > 0)
      .map((toast) => setTimeout(() => close(toast.id), autoDismissMs(toast.kind)))
    return () => timers.forEach(clearTimeout)
  }, [items, close])

  if (items.length === 0) return null

  return (
    <div className="toasts" role="status" aria-live="polite">
      {items.map((toast) => (
        <div
          key={toast.id}
          className={`toast ${toast.kind}${leaving.has(toast.id) ? ' out' : ''}`}
        >
          <div className="toast-head">
            <span className="toast-message">{toast.message}</span>
            <div className="actions">
              {toast.detail && (
                <button type="button" className="link" onClick={() => setOpen(open === toast.id ? null : toast.id)}>
                  {open === toast.id ? t('common.collapse') : t('error.details')}
                </button>
              )}
              <button
                type="button"
                className="icon-btn"
                aria-label={t('common.close')}
                title={t('common.close')}
                onClick={() => close(toast.id)}
              >
                <CloseIcon size={14} />
              </button>
            </div>
          </div>
          {open === toast.id && toast.detail && <pre className="toast-detail">{toast.detail}</pre>}
        </div>
      ))}
    </div>
  )
}
