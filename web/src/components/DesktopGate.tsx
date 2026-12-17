import { useEffect, useState, type ReactNode } from 'react'
import { DESKTOP_AUTH_EVENT, desktopStatus, type ConnectResult, type DesktopStatus } from '../desktop'
import { errorText, getLang, makeT } from '../i18n'
import { clearAuthToasts } from '../toast'
import DesktopConnect from './DesktopConnect'

// DesktopGate wraps the app in desktop mode: it shows the connect form until
// the local server has a configured profile, and returns to it whenever the
// local proxy reports that the device token is dead.
export default function DesktopGate({ children }: { children: ReactNode }) {
  const t = makeT(getLang())
  const [status, setStatus] = useState<DesktopStatus | null>(null)
  const [notice, setNotice] = useState('')
  const [loading, setLoading] = useState(true)

  useEffect(() => {
    let alive = true
    desktopStatus()
      .then((st) => {
        if (!alive) return
        setStatus(st)
        setLoading(false)
      })
      .catch((err) => {
        if (!alive) return
        setStatus({ configured: false, server_url: '', client_version: '' })
        setNotice(err instanceof Error ? err.message : String(err))
        setLoading(false)
      })

    const onAuth = (e: Event) => {
      const detail = (e as CustomEvent).detail as { code?: string; message?: string } | undefined
      const code = detail?.code ?? ''
      setNotice(errorText(code, getLang()) ?? detail?.message ?? t('desktop.gate.auth_required'))
      setStatus((prev) => (prev ? { ...prev, configured: false } : prev))
    }
    window.addEventListener(DESKTOP_AUTH_EVENT, onAuth)
    return () => {
      alive = false
      window.removeEventListener(DESKTOP_AUTH_EVENT, onAuth)
    }
  }, [])

  function onConnected(result: ConnectResult) {
    clearAuthToasts()
    setNotice('')
    setStatus((prev) => ({
      configured: true,
      server_url: result.server_url,
      client_version: prev?.client_version ?? '',
      api_version: result.api_version,
    }))
  }

  if (loading) return <p className="muted desktop-loading">{t('desktop.gate.loading')}</p>
  if (status?.configured && !notice) return <>{children}</>
  return (
    <DesktopConnect
      initialServerURL={status?.server_url ?? ''}
      notice={notice}
      onConnected={onConnected}
    />
  )
}