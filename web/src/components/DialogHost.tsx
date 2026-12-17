import { useEffect, useState } from 'react'
import { setDialogHost, type DialogRequest } from '../dialog'
import { getLang, makeT } from '../i18n'

// DialogHost renders the in-app confirm/prompt modal used in desktop mode.
// On the web it stays idle: the helpers call native window.confirm/prompt.
export default function DialogHost() {
  const t = makeT(getLang())
  const [req, setReq] = useState<DialogRequest | null>(null)
  const [value, setValue] = useState('')

  useEffect(() => {
    setDialogHost((incoming) => {
      setReq(incoming)
      if (incoming.kind === 'prompt') setValue(incoming.defaultValue)
    })
    return () => setDialogHost(null)
  }, [])

  if (!req) return null
  const current = req
  function close(result: boolean | string | null) {
    if (current.kind === 'confirm') current.resolve(Boolean(result))
    else current.resolve(typeof result === 'string' ? result : null)
    setReq(null)
  }

  return (
    <div
      className="modal-backdrop dialog-backdrop"
      onClick={() => close(current.kind === 'confirm' ? false : null)}
    >
      <div
        className="modal dialog-modal"
        role="dialog"
        aria-modal="true"
        onClick={(e) => e.stopPropagation()}
      >
        <p className="dialog-message">{current.message}</p>
        {current.kind === 'prompt' && (
          <input
            className="dialog-input"
            type="text"
            autoFocus
            value={value}
            onChange={(e) => setValue(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter') close(value)
              if (e.key === 'Escape') close(null)
            }}
          />
        )}
        <div className="actions">
          <button type="button" onClick={() => close(current.kind === 'confirm' ? false : null)}>
            {t('common.cancel')}
          </button>
          <button
            type="button"
            className="primary"
            onClick={() => close(current.kind === 'confirm' ? true : value)}
          >
            {t('dialog.confirm')}
          </button>
        </div>
      </div>
    </div>
  )
}