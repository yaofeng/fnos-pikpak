import { useCallback, useEffect, useState } from 'react'
import { ApiError, apiDelete, apiGet, apiPost } from '../api'
import { copyText } from '../clipboard'
import { dateText } from '../dates'
import { isDesktop } from '../desktop'
import {
  tokenState,
  type CreatedDesktopToken,
  type DesktopToken,
  type TokenState,
} from '../desktopTokens'
import { getLang, makeT } from '../i18n'
import { notifyError } from '../toast'

function stateLabel(state: TokenState, t: (key: string) => string): string {
  if (state === 'expired') return t('settings.desktop_tokens.state_expired')
  if (state === 'expiring') return t('settings.desktop_tokens.state_expiring')
  return t('settings.desktop_tokens.state_active')
}

// DesktopTokens is the gateway-side device-token manager shown in Settings.
// Desktop mode hides it entirely: a device token can never manage tokens.
export default function DesktopTokens() {
  const t = makeT(getLang())
  const [tokens, setTokens] = useState<DesktopToken[]>([])
  const [loading, setLoading] = useState(true)
  const [busy, setBusy] = useState('')
  const [name, setName] = useState('')
  const [created, setCreated] = useState<CreatedDesktopToken | null>(null)
  const [copyMsg, setCopyMsg] = useState('')
  const [error, setError] = useState('')

  const load = useCallback(async () => {
    try {
      const res = await apiGet<{ items: DesktopToken[] }>('desktop-tokens')
      setTokens(res.items ?? [])
    } catch (err) {
      setError(err instanceof ApiError ? err.message : String(err))
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => {
    if (isDesktop()) return
    void load()
  }, [load])

  if (isDesktop()) return null

  async function create() {
    const trimmed = name.trim()
    if (!trimmed) {
      setError(t('settings.desktop_tokens.name_required'))
      return
    }
    setBusy('create')
    setError('')
    try {
      const res = await apiPost<CreatedDesktopToken>('desktop-tokens', { name: trimmed })
      setCreated(res)
      setCopyMsg('')
      setName('')
      await load()
    } catch (err) {
      setError(err instanceof ApiError ? err.message : String(err))
    } finally {
      setBusy('')
    }
  }

  async function rotate(id: string) {
    if (typeof window !== 'undefined' && !window.confirm(t('settings.desktop_tokens.rotate_confirm'))) return
    setBusy(id)
    setError('')
    try {
      const res = await apiPost<CreatedDesktopToken>(`desktop-tokens/${id}/rotate`, {})
      setCreated(res)
      setCopyMsg('')
      await load()
    } catch (err) {
      setError(err instanceof ApiError ? err.message : String(err))
    } finally {
      setBusy('')
    }
  }

  async function revoke(id: string) {
    if (typeof window !== 'undefined' && !window.confirm(t('settings.desktop_tokens.revoke_confirm'))) return
    setBusy(id)
    setError('')
    try {
      await apiDelete(`desktop-tokens/${id}`)
      await load()
    } catch (err) {
      const message = err instanceof ApiError ? err.message : String(err)
      setError(message)
      notifyError(message)
    } finally {
      setBusy('')
    }
  }

  async function copyToken() {
    if (!created) return
    const ok = await copyText(created.token)
    setCopyMsg(ok ? t('settings.desktop_tokens.copied') : t('settings.desktop_tokens.copy_failed'))
  }

  const now = new Date()
  return (
    <section className="card">
      <div className="card-header">
        <h2>{t('settings.desktop_tokens.title')}</h2>
      </div>
      <p className="muted">{t('settings.desktop_tokens.hint')}</p>

      <div className="actions token-create">
        <input
          type="text"
          maxLength={64}
          value={name}
          placeholder={t('settings.desktop_tokens.name_placeholder')}
          onChange={(e) => setName(e.target.value)}
        />
        <button type="button" disabled={busy !== ''} onClick={() => void create()}>
          {busy === 'create' ? t('settings.desktop_tokens.creating') : t('settings.desktop_tokens.create')}
        </button>
      </div>
      {error && <p className="error">{error}</p>}

      {loading ? (
        <p className="muted">{t('settings.desktop_tokens.loading')}</p>
      ) : tokens.length === 0 ? (
        <p className="muted">{t('settings.desktop_tokens.empty')}</p>
      ) : (
        <table className="table token-table">
          <thead>
            <tr>
              <th>{t('settings.desktop_tokens.col_name')}</th>
              <th>{t('settings.desktop_tokens.col_state')}</th>
              <th>{t('settings.desktop_tokens.col_created')}</th>
              <th>{t('settings.desktop_tokens.col_expires')}</th>
              <th>{t('settings.desktop_tokens.col_last_used')}</th>
              <th>{t('settings.desktop_tokens.col_actions')}</th>
            </tr>
          </thead>
          <tbody>
            {tokens.map((tok) => {
              const state = tokenState(tok.expires_at, now)
              const lastUsed = tok.last_used_at ? (
                <span title={[tok.last_used_ip, tok.last_used_ua].filter(Boolean).join(' · ')}>
                  {dateText(tok.last_used_at)}
                </span>
              ) : (
                <span className="muted">{t('settings.desktop_tokens.last_used_none')}</span>
              )
              return (
                <tr key={tok.id}>
                  <td>{tok.name}</td>
                  <td>
                    <span className={state === 'active' ? 'tag tag-pass' : 'tag tag-warn'}>
                      {stateLabel(state, t)}
                    </span>
                  </td>
                  <td>{dateText(tok.created_at)}</td>
                  <td>{dateText(tok.expires_at)}</td>
                  <td>{lastUsed}</td>
                  <td>
                    <div className="actions">
                      <button type="button" disabled={busy !== ''} onClick={() => void rotate(tok.id)}>
                        {t('settings.desktop_tokens.rotate')}
                      </button>
                      <button type="button" disabled={busy !== ''} onClick={() => void revoke(tok.id)}>
                        {t('settings.desktop_tokens.revoke')}
                      </button>
                    </div>
                  </td>
                </tr>
              )
            })}
          </tbody>
        </table>
      )}

      {created && (
        <div className="modal-backdrop">
          <div className="modal token-reveal">
            <h2>{t('settings.desktop_tokens.created_title')}</h2>
            <p>
              <strong>{created.name}</strong>
            </p>
            <p className="mono token-plaintext">{created.token}</p>
            <div className="actions">
              <button type="button" onClick={() => void copyToken()}>
                {t('settings.desktop_tokens.copy')}
              </button>
              <button type="button" onClick={() => setCreated(null)}>
                {t('settings.desktop_tokens.close')}
              </button>
            </div>
            {copyMsg && <p className="muted small">{copyMsg}</p>}
            <p className="error">{t('settings.desktop_tokens.created_notice')}</p>
          </div>
        </div>
      )}
    </section>
  )
}