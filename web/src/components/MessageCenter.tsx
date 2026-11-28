import { useEffect, useRef, useState } from 'react'
import { getLang, makeT } from '../i18n'
import {
  clearMessages,
  deleteMessage,
  getHistory,
  markAllSeen,
  subscribeToasts,
  unreadCount,
  type Message,
} from '../toast'
import { BellIcon, CloseIcon } from './icons'

// MessageCenter is the session's notification history: a fixed bell at the
// top-right whose panel lists every notification the session raised. The
// store keeps insertion order — a deduped entry keeps its original index even
// after its timestamp refreshed — so the panel sorts its own copy by `at`
// instead of trusting array order.
export default function MessageCenter() {
  const [open, setOpen] = useState(false)
  const [messages, setMessages] = useState<Message[]>(getHistory)
  const [unread, setUnread] = useState(unreadCount)
  // The one entry whose raw detail is expanded, like Toaster's single slot.
  const [detailId, setDetailId] = useState<number | null>(null)
  const rootRef = useRef<HTMLDivElement>(null)
  const t = makeT(getLang())

  useEffect(
    () =>
      subscribeToasts(() => {
        setMessages([...getHistory()])
        setUnread(unreadCount())
      }),
    [],
  )

  // Opening the panel reads everything; so does a message that lands while it
  // is open — the badge must not outlive a panel already showing the line.
  useEffect(() => {
    if (open) markAllSeen()
  }, [open, messages])

  // One click anywhere outside the bell and its panel closes it, like the
  // context menus (Search.tsx). Clicks inside are ignored, which is what lets
  // the bell toggle and the panel's own buttons keep the panel up.
  useEffect(() => {
    if (!open) return
    const close = (e: MouseEvent) => {
      if (rootRef.current?.contains(e.target as Node)) return
      setOpen(false)
    }
    window.addEventListener('click', close)
    return () => window.removeEventListener('click', close)
  }, [open])

  const shown = [...messages].sort((a, b) => b.at - a.at)

  return (
    <div className="msg-root" ref={rootRef}>
      <button
        type="button"
        className="icon-btn msg-bell"
        aria-label={t('msg.title')}
        aria-expanded={open}
        title={t('msg.title')}
        onClick={() => setOpen(!open)}
      >
        <BellIcon size={18} />
        {unread > 0 && <span className="msg-badge">{unread > 99 ? '99+' : unread}</span>}
      </button>
      {open && (
        <div className="msg-panel" role="dialog" aria-label={t('msg.title')}>
          <div className="msg-head">
            <span>{t('msg.title')}</span>
            {messages.length > 0 && (
              <button
                type="button"
                className="link"
                onClick={() => {
                  clearMessages()
                  setDetailId(null)
                }}
              >
                {t('msg.clear')}
              </button>
            )}
          </div>
          {messages.length === 0 ? (
            <p className="msg-empty">{t('msg.empty')}</p>
          ) : (
            <ul className="msg-list">
              {shown.map((m) => (
                <li key={m.id} className="msg-item">
                  <span className={`msg-dot ${m.kind}`} aria-hidden="true" />
                  <div className="msg-body">
                    <div className="msg-text">{m.message}</div>
                    <div className="msg-meta">
                      {m.count > 1 && <span className="msg-count">×{m.count}</span>}
                      <span className="msg-time">{new Date(m.at).toLocaleString()}</span>
                      {m.kind === 'error' && m.detail && (
                        <button
                          type="button"
                          className="link"
                          onClick={() => setDetailId(detailId === m.id ? null : m.id)}
                        >
                          {detailId === m.id ? t('common.collapse') : t('error.details')}
                        </button>
                      )}
                    </div>
                    {detailId === m.id && m.kind === 'error' && m.detail && (
                      <pre className="toast-detail">{m.detail}</pre>
                    )}
                  </div>
                  <button
                    type="button"
                    className="icon-btn msg-delete"
                    aria-label={t('error.dismiss')}
                    title={t('error.dismiss')}
                    onClick={() => deleteMessage(m.id)}
                  >
                    <CloseIcon size={14} />
                  </button>
                </li>
              ))}
            </ul>
          )}
        </div>
      )}
    </div>
  )
}
