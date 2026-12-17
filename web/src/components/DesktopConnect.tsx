import { useState, type FormEvent } from 'react'
import {
  ClientError,
  desktopConnect,
  isValidServerURL,
  normalizeServerURL,
  type ConnectResult,
} from '../desktop'
import { errorText, getLang, makeT } from '../i18n'

type Props = {
  initialServerURL?: string
  notice?: string
  onConnected: (result: ConnectResult) => void
}

// DesktopConnect is the first screen of the desktop client: it asks for the
// NAS server address and a device token created in the fnOS web Settings page.
// The token passes through the WebView exactly once and is never echoed.
export default function DesktopConnect({ initialServerURL = '', notice, onConnected }: Props) {
  const t = makeT(getLang())
  const [serverURL, setServerURL] = useState(initialServerURL)
  const [token, setToken] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  async function submit(e: FormEvent) {
    e.preventDefault()
    if (!isValidServerURL(serverURL)) {
      setError(t('desktop.connect.invalid_url'))
      return
    }
    const trimmedToken = token.trim()
    if (!trimmedToken) {
      setError(t('desktop.connect.token_required'))
      return
    }
    setBusy(true)
    setError('')
    try {
      const result = await desktopConnect(normalizeServerURL(serverURL), trimmedToken)
      setToken('')
      onConnected(result)
    } catch (err) {
      if (err instanceof ClientError) {
        setError(errorText(err.code, getLang()) ?? err.message)
      } else {
        setError(err instanceof Error ? err.message : String(err))
      }
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="desktop-connect">
      <form className="card desktop-connect-card" onSubmit={(e) => void submit(e)}>
        <h2>{t('desktop.connect.title')}</h2>
        {notice && <p className="notice danger">{notice}</p>}
        <p className="muted">{t('desktop.connect.hint')}</p>
        <label className="field">
          <span>{t('desktop.connect.server_label')}</span>
          <input
            type="text"
            value={serverURL}
            placeholder="http://nas:8788"
            autoComplete="off"
            onChange={(e) => setServerURL(e.target.value)}
          />
        </label>
        <label className="field">
          <span>{t('desktop.connect.token_label')}</span>
          <input
            type="password"
            value={token}
            autoComplete="off"
            placeholder="pkdt_..."
            onChange={(e) => setToken(e.target.value)}
          />
        </label>
        {error && <p className="error">{error}</p>}
        <div className="actions">
          <button type="submit" className="primary" disabled={busy}>
            {busy ? t('desktop.connect.connecting') : t('desktop.connect.submit')}
          </button>
        </div>
      </form>
    </div>
  )
}