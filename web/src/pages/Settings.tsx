import { useCallback, useEffect, useRef, useState } from 'react'
import { useLocation, useNavigate } from 'react-router-dom'
import {
  ApiError,
  apiDownload,
  apiDownloadPost,
  apiGet,
  apiGetQuiet,
  apiPut,
  apiUploadJSON,
} from '../api'
import { attachPassphrase, isEncryptedBackup, restoreSummary, type RestoreResult } from '../backup'
import { dateText } from '../dates'
import { formatSize } from '../files'
import { askPath, hostAvailable, pickDirectory } from '../fnosSdk'
import {
  cacheSummary,
  changedSettings,
  diagDatabaseSize,
  globalSettingKeys,
  pickSettings,
  userSettingKeys,
  type CacheStatus,
  type SettingValues,
} from '../settings'
import { AccountSection } from '../components/AccountSection'
import DesktopTokens from '../components/DesktopTokens'
import ServerBrowser from '../components/ServerBrowser'
import CacheManager from './CacheManager'
import LogsPage from './LogsPage'
import { reportCacheAlerts } from '../cacheAlerts'
import {
  checkForUpdate,
  desktopDisconnect,
  desktopStatus,
  isDesktop,
  openUpdateDownload,
  pickerMode,
  type ClientTokenInfo,
  type DesktopStatus,
  type UpdateResult,
} from '../desktop'
import { tokenState } from '../desktopTokens'
import { errorText, getLang, makeT } from '../i18n'
import { notify, notifyError } from '../toast'
import { confirmAction } from '../dialog'

type Me = { uid: number; bound: boolean; display_name: string }

type Folder = { path: string; semantic_path: string }

type Failure = {
  kind: string
  id: string
  error_code: string
  error_message: string
  updated_at: string
}

type Diag = {
  version: string
  uid: number
  bound: boolean
  db_bytes: number
  // cache_db_bytes is absent with PIKPAK_CACHE_DB=off or a missing cache file.
  cache_db_bytes?: number
  downloads: Record<string, number>
  uploads: Record<string, number>
  recent_failures: Failure[]
  granted_folders: number
  fnos_available: boolean
}

// Import summary for POST /api/share-cache/import.
type CacheImportResult = { shares: number; dirs: number; entries: number; skipped: number }

// Option labels are i18n keys, resolved with the page's t at render time.
const conflictOptions = [
  { value: 'rename', key: 'settings.conflict_rename' },
  { value: 'skip', key: 'settings.conflict_skip' },
  { value: 'overwrite', key: 'settings.conflict_overwrite' },
]

const playModeOptions = [
  { value: 'proxy', key: 'settings.play_proxy' },
  { value: 'redirect', key: 'settings.play_redirect' },
]

const playerOptions = [
  { value: 'builtin', key: 'settings.player_builtin' },
  { value: 'iina', key: 'settings.player_iina' },
]

const tileSizeOptions = [
  { value: 'small', key: 'settings.tile_small' },
  { value: 'medium', key: 'settings.tile_medium' },
  { value: 'large', key: 'settings.tile_large' },
]

// Language names stay in their own language by convention — a label like
// 「中文」 is not translated into English.
const languageOptions = [
  { value: 'zh-CN', label: '中文' },
  { value: 'en', label: 'English' },
]

const searchScopeOptions = [
  { value: 'share', key: 'settings.scope_share' },
  { value: 'all', key: 'settings.scope_all' },
]

type DesktopSelf = ClientTokenInfo & { server_version?: string }

// DesktopSettingsCard replaces the token manager in desktop mode: it shows the
// active connection, the client version, manual update checks and disconnect.
function DesktopSettingsCard() {
  const lang = getLang()
  const t = makeT(lang)
  const [status, setStatus] = useState<DesktopStatus | null>(null)
  const [self, setSelf] = useState<DesktopSelf | null>(null)
  const [update, setUpdate] = useState<UpdateResult | null>(null)
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')

  useEffect(() => {
    let alive = true
    Promise.all([desktopStatus(), apiGet<DesktopSelf>('desktop-token/self')])
      .then(([st, info]) => {
        if (!alive) return
        setStatus(st)
        setSelf(info)
      })
      .catch((err) => {
        if (alive) setError(err instanceof Error ? err.message : String(err))
      })
    return () => {
      alive = false
    }
  }, [])

  async function check() {
    setBusy('update')
    setError('')
    try {
      setUpdate(await checkForUpdate())
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err))
    } finally {
      setBusy('')
    }
  }

  async function openDownload() {
    try {
      await openUpdateDownload()
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err))
    }
  }

  async function disconnect() {
    if (!(await confirmAction(t('desktop.settings.disconnect_confirm')))) return
    setBusy('disconnect')
    setError('')
    try {
      await desktopDisconnect()
      if (typeof window !== 'undefined') window.location.reload()
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err))
      setBusy('')
    }
  }

  const state = self ? tokenState(self.expires_at, new Date()) : null
  const reason = update?.reason ?? ''
  return (
    <section className="card">
      <div className="card-header">
        <h2>{t('desktop.settings.title')}</h2>
        <button type="button" disabled={busy !== ''} onClick={() => void disconnect()}>
          {t('desktop.settings.disconnect')}
        </button>
      </div>
      {error && <p className="error">{error}</p>}
      <dl className="kv">
        <dt>{t('desktop.settings.server')}</dt>
        <dd className="mono">{status?.server_url || '—'}</dd>
        <dt>{t('desktop.settings.client_version')}</dt>
        <dd>{status?.client_version || '—'}</dd>
        <dt>{t('desktop.settings.token_name')}</dt>
        <dd>{self?.name || '—'}</dd>
        <dt>{t('desktop.settings.token_expires')}</dt>
        <dd>
          {self ? dateText(self.expires_at) : '—'}
          {state === 'expired' && (
            <span className="tag tag-warn"> {t('desktop.settings.token_state_expired')}</span>
          )}
          {state === 'expiring' && (
            <span className="tag tag-warn"> {t('desktop.settings.token_state_expiring')}</span>
          )}
          {state === 'active' && (
            <span className="tag tag-pass"> {t('desktop.settings.token_state_active')}</span>
          )}
        </dd>
      </dl>
      {state && state !== 'active' && <p className="error">{t('desktop.settings.token_warn')}</p>}
      <div className="actions">
        <button type="button" disabled={busy !== ''} onClick={() => void check()}>
          {busy === 'update' ? t('desktop.settings.checking') : t('desktop.settings.check_update')}
        </button>
        {update?.available && (
          <button type="button" onClick={() => void openDownload()}>
            {t('desktop.settings.open_download')}
          </button>
        )}
      </div>
      {update && (
        <div className="desktop-update-result">
          {update.available ? (
            <>
              <p>
                {t('desktop.settings.update_available').replace(
                  '{version}',
                  update.latest ?? '',
                )}
              </p>
              {update.notes && <p className="muted small">{update.notes}</p>}
            </>
          ) : reason === 'up_to_date' ? (
            <p className="muted">{t('desktop.settings.up_to_date')}</p>
          ) : reason === 'feed_not_configured' ? (
            <p className="muted">{t('desktop.settings.feed_not_configured')}</p>
          ) : (
            <p className="muted">
              {t('desktop.settings.update_failed').replace('{reason}', reason || 'unknown')}
            </p>
          )}
        </div>
      )}
    </section>
  )
}

function optionLabel(options: { value: string; key?: string; label?: string }[], value: string, t: (key: string) => string): string {
  for (const o of options) {
    if (o.value === value) return o.key ? t(o.key) : (o.label ?? value)
  }
  return value
}

function kindLabel(kind: string, t: (key: string) => string): string {
  return kind === 'upload' ? t('about.kind_upload') : t('about.kind_download')
}

export default function Settings() {
  const lang = getLang()
  const t = makeT(lang)
  const [me, setMe] = useState<Me | null>(null)
  const [globalSettings, setGlobalSettings] = useState<SettingValues>({})
  const [userSettings, setUserSettings] = useState<SettingValues>({})
  const [folders, setFolders] = useState<Folder[]>([])
  const [diag, setDiag] = useState<Diag | null>(null)
  const [dirPickerOpen, setDirPickerOpen] = useState(false)
  const [saving, setSaving] = useState('')
  const [backupBusy, setBackupBusy] = useState('')
  // Full (encrypted) export: the checkbox reveals the passphrase pair.
  const [fullBackup, setFullBackup] = useState(false)
  const [pass, setPass] = useState('')
  const [pass2, setPass2] = useState('')
  // An encrypted backup waits here until its passphrase is entered.
  const [pendingBackup, setPendingBackup] = useState<{ text: string } | null>(null)
  const [importPass, setImportPass] = useState('')
  const backupFile = useRef<HTMLInputElement>(null)
  // Share index cache: status is background information, so a failed read
  // shows zeros instead of raising a toast on every visit.
  const [cacheStatus, setCacheStatus] = useState<CacheStatus | null>(null)
  const [cacheBusy, setCacheBusy] = useState('')
  const cacheFile = useRef<HTMLInputElement>(null)
  // Three failed status reads end the crawl poll: a broken connection must
  // not leave a timer running forever.
  const cachePollFails = useRef(0)
  // Baseline = what the server currently holds, so a save only sends edits.
  const baseline = useRef<{ global: SettingValues; user: SettingValues }>({ global: {}, user: {} })

  const load = useCallback(async () => {
    const results = await Promise.allSettled([
      apiGet<Me>('me'),
      apiGet<SettingValues>('settings'),
      apiGet<SettingValues>('user-settings'),
      apiGet<{ items: Folder[] }>('fs/folders'),
      apiGet<Diag>('diag'),
      apiGetQuiet<CacheStatus>('share-cache/status'),
    ])
    const [gotMe, gotGlobal, gotUser, gotFolders, gotDiag, gotCache] = results
    if (gotMe.status === 'fulfilled') setMe(gotMe.value)
    if (gotGlobal.status === 'fulfilled') {
      setGlobalSettings(gotGlobal.value)
      baseline.current.global = gotGlobal.value
    }
    if (gotUser.status === 'fulfilled') {
      setUserSettings(gotUser.value)
      baseline.current.user = gotUser.value
    }
    if (gotFolders.status === 'fulfilled') setFolders(gotFolders.value.items ?? [])
    if (gotDiag.status === 'fulfilled') setDiag(gotDiag.value)
    // A failed status read must not break the page: the card reads as an
    // empty cache rather than keeping numbers that may no longer be true.
    if (gotCache.status === 'fulfilled') {
      reportCacheAlerts(gotCache.value, makeT(getLang()))
      setCacheStatus(gotCache.value)
    } else {
      setCacheStatus(null)
    }
  }, [])

  useEffect(() => {
    void load()
  }, [load])

  const location = useLocation()
  const navigate = useNavigate()
  // The cache manager is this page's subpage: it replaces the settings cards
  // and returns here with its back button.
  const lastPath = useRef(location.pathname)
  useEffect(() => {
    const cameFromManager = lastPath.current === '/settings/cache'
    lastPath.current = location.pathname
    if (!cameFromManager || location.pathname !== '/settings') return
    // The manager can refresh or clear shares while this summary is hidden
    // behind it, so the numbers are re-read on the way back.
    apiGetQuiet<CacheStatus>('share-cache/status')
      .then((next) => {
        reportCacheAlerts(next, makeT(getLang()))
        setCacheStatus(next)
      })
      .catch(() => {})
  }, [location.pathname])

  // One 保存 button covers the whole page: each scope is sent only when one of
  // its keys changed, so a save never rewrites settings the user did not touch.
  async function saveAll() {
    const userPatch = changedSettings(baseline.current.user, pickSettings(userSettings, userSettingKeys))
    const globalPatch = changedSettings(baseline.current.global, pickSettings(globalSettings, globalSettingKeys))
    if (Object.keys(userPatch).length === 0 && Object.keys(globalPatch).length === 0) {
      notify(t('settings.no_changes'), 'info')
      return
    }
    setSaving('save')
    try {
      // The note follows the language this save just persisted — the same save
      // can flip the UI language, and the closure's t still speaks the old one
      // because App re-renders (and re-syncs setLang) only after this tick.
      let savedLang = lang
      const notes: string[] = []
      if (Object.keys(userPatch).length > 0) {
        const next = await apiPut<SettingValues>('user-settings', userPatch)
        setUserSettings(next)
        baseline.current.user = next
        if (next.language === 'en' || next.language === 'zh-CN') {
          savedLang = next.language
          window.dispatchEvent(new CustomEvent('pikpak:language', { detail: next.language }))
        }
        if (next.tile_size) {
          window.dispatchEvent(new CustomEvent('pikpak:tile-size', { detail: next.tile_size }))
        }
        notes.push(makeT(savedLang)('settings.saved'))
      }
      if (Object.keys(globalPatch).length > 0) {
        const next = await apiPut<SettingValues>('settings', globalPatch)
        setGlobalSettings(next)
        baseline.current.global = next
        notes.push(makeT(savedLang)('settings.saved'))
        if ('download_concurrency' in globalPatch) notes.push(makeT(savedLang)('settings.concurrency_restart'))
      }
      // One-shot success receipts ride the notification center like every
      // other notice; no inline copy lingers on the page.
      notify(notes.join(savedLang === 'en' ? '; ' : '；'), 'info')
    } catch (e) {
      if (!(e instanceof ApiError)) notifyError((e as Error).message)
    } finally {
      setSaving('')
    }
  }

  async function chooseDownloadDir() {
    if (pickerMode(hostAvailable()) === 'server') {
      setDirPickerOpen(true)
      return
    }
    let dir = ''
    if (hostAvailable()) {
      const picked = await pickDirectory(t('settings.pick_dir_dialog'))
      if (!picked.length) return
      dir = picked[0]
    } else {
      const asked = askPath(t('settings.ask_dir'))
      if (!asked) return
      dir = asked
    }
    editUser('download_dir', dir)
  }

  async function exportBackup() {
    // A full backup encrypts credentials and the app key with this passphrase.
    // Check it before the request so a typo never produces an unopenable file.
    if (fullBackup) {
      if ([...pass].length < 8) {
        notify(t('backup.passphrase_short'), 'warn')
        return
      }
      if (pass !== pass2) {
        notify(t('backup.passphrase_mismatch'), 'warn')
        return
      }
    }
    setBackupBusy('export')
    try {
      const { blob, filename } = fullBackup
        ? await apiDownloadPost('backup/full', { passphrase: pass })
        : await apiDownload('backup')
      const url = URL.createObjectURL(blob)
      const link = document.createElement('a')
      link.href = url
      link.download = filename
      link.style.display = 'none'
      document.body.appendChild(link)
      link.click()
      link.remove()
      // Revoking immediately can cancel the save in some browsers; give the
      // download a moment to start.
      setTimeout(() => URL.revokeObjectURL(url), 1000)
      notify(t('backup.exported').replace('{name}', filename), 'info')
      // A full export used the passphrase pair; drop it so it never lingers
      // in form state. The plain export has no passphrase to clear.
      if (fullBackup) {
        setPass('')
        setPass2('')
      }
    } catch (e) {
      if (!(e instanceof ApiError)) notifyError((e as Error).message)
    } finally {
      setBackupBusy('')
    }
  }

  async function restoreBackupFile(text: string) {
    setBackupBusy('restore')
    try {
      const result = await apiUploadJSON<RestoreResult>('restore', text)
      notify(restoreSummary(result, lang), 'info')
      setPendingBackup(null)
      setImportPass('')
      // The restore may have overwritten settings this form is showing, and
      // other pages showing accounts have to refetch them.
      await load()
      window.dispatchEvent(new Event('pikpak:account-changed'))
    } catch (e) {
      if (!(e instanceof ApiError)) notifyError((e as Error).message)
    } finally {
      setBackupBusy('')
    }
  }

  function onBackupFilePicked(e: React.ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0]
    // Clear the input so picking the same file again still fires a change.
    e.target.value = ''
    if (!file) return
    void (async () => {
      const text = await file.text()
      if (isEncryptedBackup(text)) {
        setPendingBackup({ text })
        setImportPass('')
        return
      }
      await restoreBackupFile(text)
    })()
  }

  function submitPendingBackup() {
    if (!pendingBackup) return
    if (importPass === '') {
      notify(errorText('backup_passphrase_required', lang) ?? t('backup.import_passphrase'), 'warn')
      return
    }
    void restoreBackupFile(attachPassphrase(pendingBackup.text, importPass))
  }

  function cancelPendingBackup() {
    setPendingBackup(null)
    setImportPass('')
  }

  async function exportCache() {
    setCacheBusy('export')
    try {
      const { blob, filename } = await apiDownload('share-cache/export')
      const url = URL.createObjectURL(blob)
      const link = document.createElement('a')
      link.href = url
      link.download = filename
      link.style.display = 'none'
      document.body.appendChild(link)
      link.click()
      link.remove()
      // Revoking immediately can cancel the save in some browsers.
      setTimeout(() => URL.revokeObjectURL(url), 1000)
      notify(t('cache.exported').replace('{name}', filename), 'info')
    } catch (e) {
      if (!(e instanceof ApiError)) notifyError((e as Error).message)
    } finally {
      setCacheBusy('')
    }
  }

  async function importCacheFile(text: string) {
    setCacheBusy('import')
    try {
      const result = await apiUploadJSON<CacheImportResult>('share-cache/import', text)
      notify(
        t('cache.imported')
          .replace('{shares}', String(result.shares))
          .replace('{dirs}', String(result.dirs))
          .replace('{entries}', String(result.entries)),
        'info',
      )
      // The imported rows replace the status the card was showing.
      await load()
    } catch (e) {
      if (!(e instanceof ApiError)) notifyError((e as Error).message)
    } finally {
      setCacheBusy('')
    }
  }

  function onCacheFilePicked(e: React.ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0]
    // Clear the input so picking the same file again still fires a change.
    e.target.value = ''
    if (!file) return
    void (async () => {
      try {
        await importCacheFile(await file.text())
      } catch (e) {
        if (!(e instanceof ApiError)) notifyError((e as Error).message)
      }
    })()
  }

  function editUser(key: string, value: string) {
    setUserSettings((prev) => ({ ...prev, [key]: value }))
  }

  function editGlobal(key: string, value: string) {
    setGlobalSettings((prev) => ({ ...prev, [key]: value }))
  }

  const dirty =
    Object.keys(changedSettings(baseline.current.user, pickSettings(userSettings, userSettingKeys))).length > 0 ||
    Object.keys(changedSettings(baseline.current.global, pickSettings(globalSettings, globalSettingKeys))).length > 0

  const cache = cacheSummary(cacheStatus)
  const cacheCrawling = (cacheStatus?.items ?? []).some((item) => item.crawling)
  // A running crawl keeps the summary live while this page is in view.
  // The manager runs its own poll while it is showing, so this one stays off.
  useEffect(() => {
    if (!cacheCrawling || location.pathname === '/settings/cache') {
      cachePollFails.current = 0
      return
    }
    const timer = window.setInterval(() => {
      apiGetQuiet<CacheStatus>('share-cache/status')
        .then((next) => {
          cachePollFails.current = 0
          reportCacheAlerts(next, makeT(getLang()))
          setCacheStatus(next)
        })
        .catch(() => {
          cachePollFails.current += 1
          if (cachePollFails.current >= 3) window.clearInterval(timer)
        })
    }, 2000)
    return () => window.clearInterval(timer)
  }, [cacheCrawling, location.pathname])

  let cacheFoldersDone = 0
  let cacheEntriesDone = 0
  for (const item of cacheStatus?.items ?? []) {
    if (!item.crawling) continue
    cacheFoldersDone += item.folders_done
    cacheEntriesDone += item.entries_done
  }

  // One line: the total plus the per-database breakdown when the split cache
  // exists; PIKPAK_CACHE_DB=off or a missing cache file leaves the business
  // size alone.
  const dbSize = diagDatabaseSize(diag)

  if (location.pathname === '/settings/cache') return <CacheManager />
  if (location.pathname === '/settings/logs') return <LogsPage />

  return (
    <>
      <header className="page-header">
        <h1>{t('nav.settings')}</h1>
        <span className="muted">{t('settings.privacy_line').replace('{uid}', String(me?.uid ?? '—'))}</span>
      </header>
      <AccountSection />

      <section className="card preferences">
        <div className="card-header">
          <h2>{t('settings.title')}</h2>
          <div className="settings-bar">
            {dirty && <span className="muted small">{t('settings.dirty')}</span>}
            <button
              type="button"
              className={dirty ? 'primary' : undefined}
              disabled={saving === 'save'}
              onClick={() => void saveAll()}
            >
              {saving === 'save' ? t('settings.saving') : t('settings.save')}
            </button>
          </div>
        </div>

        <label className="field">
          <span>{t('settings.conflict')}</span>
          <select value={userSettings.conflict ?? 'rename'} onChange={(e) => editUser('conflict', e.target.value)}>
            {conflictOptions.map((o) => (
              <option key={o.value} value={o.value}>
                {t(o.key)}
              </option>
            ))}
          </select>
        </label>
        <p className="muted small">
          {t('settings.current_prefix').replace('{label}', optionLabel(conflictOptions, userSettings.conflict ?? 'rename', t))}
        </p>

        <label className="field">
          <span>{t('settings.download_dir')}</span>
          <div className="dir-row">
            <input
              value={userSettings.download_dir ?? ''}
              placeholder={t('settings.download_dir_placeholder')}
              onChange={(e) => editUser('download_dir', e.target.value)}
            />
            <button type="button" onClick={() => void chooseDownloadDir()}>
              {t('settings.pick_dir')}
            </button>
          </div>
        </label>
        <p className="muted small">{t('settings.download_dir_hint')}</p>

        <label className="field">
          <span>{t('settings.concurrency')}</span>
          <select
            value={globalSettings.download_concurrency ?? '2'}
            onChange={(e) => editGlobal('download_concurrency', e.target.value)}
          >
            {['1', '2', '3', '4'].map((n) => (
              <option key={n} value={n}>
                {n}
              </option>
            ))}
          </select>
        </label>
        <p className="muted small">{t('settings.concurrency_hint')}</p>

        <label className="field">
          <span>{t('settings.search_key')}</span>
          <div className="dir-row">
            <input
              type="password"
              autoComplete="off"
              value={globalSettings.search_api_key ?? ''}
              placeholder={
                globalSettings.search_api_key_set === '1' ? t('settings.search_key_set') : t('settings.search_key_unset')
              }
              onChange={(e) => editGlobal('search_api_key', e.target.value)}
            />
            {(globalSettings.search_api_key_set === '1' || (globalSettings.search_api_key ?? '') !== '') && (
              <button type="button" onClick={() => editGlobal('search_api_key', '')}>
                {t('settings.clear')}
              </button>
            )}
          </div>
        </label>
        <p className="muted small">
          {t('settings.search_key_hint_a')}
          <strong>{t('settings.search_key_hint_strong')}</strong>
          {t('settings.search_key_hint_b')}
        </p>

        <label className="field">
          <span>{t('settings.search_scope')}</span>
          <select
            value={userSettings.search_scope ?? 'share'}
            onChange={(e) => editUser('search_scope', e.target.value)}
          >
            {searchScopeOptions.map((o) => (
              <option key={o.value} value={o.value}>
                {t(o.key)}
              </option>
            ))}
          </select>
        </label>
        <p className="muted small">
          {t('settings.current_prefix').replace('{label}', optionLabel(searchScopeOptions, userSettings.search_scope ?? 'share', t))}{' '}
          {t('settings.scope_hint')}
        </p>

        <label className="field">
          <span>{t('settings.play_mode')}</span>
          <select value={userSettings.play_mode ?? 'proxy'} onChange={(e) => editUser('play_mode', e.target.value)}>
            {playModeOptions.map((o) => (
              <option key={o.value} value={o.value}>
                {t(o.key)}
              </option>
            ))}
          </select>
        </label>
        <p className="muted small">
          {t('settings.current_prefix').replace('{label}', optionLabel(playModeOptions, userSettings.play_mode ?? 'proxy', t))}
        </p>

        <label className="field">
          <span>{t('settings.player')}</span>
          <select value={userSettings.player ?? 'builtin'} onChange={(e) => editUser('player', e.target.value)}>
            {playerOptions.map((o) => (
              <option key={o.value} value={o.value}>
                {t(o.key)}
              </option>
            ))}
          </select>
        </label>
        <p className="muted small">
          {t('settings.current_prefix').replace('{label}', optionLabel(playerOptions, userSettings.player ?? 'builtin', t))}{' '}
          {t('settings.player_hint')}
        </p>

        <label className="field">
          <span>{t('settings.tile_size')}</span>
          <select value={userSettings.tile_size ?? 'small'} onChange={(e) => editUser('tile_size', e.target.value)}>
            {tileSizeOptions.map((o) => (
              <option key={o.value} value={o.value}>
                {t(o.key)}
              </option>
            ))}
          </select>
        </label>
        <p className="muted small">
          {t('settings.current_prefix').replace('{label}', optionLabel(tileSizeOptions, userSettings.tile_size ?? 'small', t))}{' '}
          {t('settings.tile_hint')}
        </p>

        <label className="field">
          <span>{t('settings.language')}</span>
          <select value={userSettings.language ?? 'zh-CN'} onChange={(e) => editUser('language', e.target.value)}>
            {languageOptions.map((o) => (
              <option key={o.value} value={o.value}>
                {o.label}
              </option>
            ))}
          </select>
        </label>
      </section>

      <section className="card">
        <div className="card-header">
          <h2>{t('backup.title')}</h2>
        </div>
        <p className="muted">{t('backup.hint')}</p>
        {isDesktop() ? (
          <p className="muted small">{t('desktop.settings.backup_note')}</p>
        ) : (
          <>
            <label className="muted small">
              <input type="checkbox" checked={fullBackup} onChange={(e) => setFullBackup(e.target.checked)} />
              {t('backup.full_checkbox')}
            </label>
            {fullBackup && (
              <>
                <label className="field">
                  <span>{t('backup.passphrase')}</span>
                  <input
                    type="password"
                    autoComplete="new-password"
                    value={pass}
                    onChange={(e) => setPass(e.target.value)}
                  />
                </label>
                <label className="field">
                  <span>{t('backup.passphrase_confirm')}</span>
                  <input
                    type="password"
                    autoComplete="new-password"
                    value={pass2}
                    onChange={(e) => setPass2(e.target.value)}
                  />
                </label>
                <p className="muted small">{t('backup.full_warning')}</p>
              </>
            )}
            <div className="actions">
              <button type="button" disabled={backupBusy !== ''} onClick={() => void exportBackup()}>
                {backupBusy === 'export' ? t('backup.exporting') : t('backup.export')}
              </button>
              <button type="button" disabled={backupBusy !== ''} onClick={() => backupFile.current?.click()}>
                {backupBusy === 'restore' ? t('backup.restoring') : t('backup.restore')}
              </button>
              <input
                ref={backupFile}
                type="file"
                accept=".json,application/json"
                style={{ display: 'none' }}
                onChange={onBackupFilePicked}
              />
            </div>
          </>
        )}
        {pendingBackup && (
          <div className="pending-backup">
            <p className="muted">{t('backup.import_passphrase')}</p>
            <div className="dir-row">
              <input
                type="password"
                autoComplete="off"
                value={importPass}
                onChange={(e) => setImportPass(e.target.value)}
              />
              <button type="button" disabled={backupBusy !== ''} onClick={submitPendingBackup}>
                {t('backup.unlock')}
              </button>
              <button type="button" disabled={backupBusy !== ''} onClick={cancelPendingBackup}>
                {t('common.cancel')}
              </button>
            </div>
          </div>
        )}
        <p className="muted small">{t('backup.warning')}</p>
      </section>

      <section className="card">
        <div className="card-header">
          <h2>{t('cache.title')}</h2>
        </div>
        <p className="muted">{t('cache.hint')}</p>
        <dl className="kv">
          <dt>{t('cache.shares')}</dt>
          <dd>{cache.shares}</dd>
          <dt>{t('cache.dirs')}</dt>
          <dd>{cache.dirs}</dd>
          <dt>{t('cache.entries')}</dt>
          <dd>{cache.entries}</dd>
          <dt>{t('cache.last_indexed')}</dt>
          <dd>{cache.indexedAt ? dateText(cache.indexedAt) : t('cache.never')}</dd>
        </dl>
        {cacheCrawling && (
          <p className="muted small">
            {t('cache.indexing')
              .replace('{folders}', String(cacheFoldersDone))
              .replace('{entries}', String(cacheEntriesDone))}
          </p>
        )}
        <div className="actions">
          {!isDesktop() && (
            <>
              <button type="button" disabled={cacheBusy !== ''} onClick={() => void exportCache()}>
                {t('cache.export')}
              </button>
              <button type="button" disabled={cacheBusy !== ''} onClick={() => cacheFile.current?.click()}>
                {t('cache.import')}
              </button>
              <input
                ref={cacheFile}
                type="file"
                accept="application/json,.json"
                style={{ display: 'none' }}
                onChange={onCacheFilePicked}
              />
            </>
          )}
          <button type="button" disabled={cacheBusy !== ''} onClick={() => navigate('/settings/cache')}>
            {t('cache.manage')}
          </button>
        </div>
        {isDesktop() && <p className="muted small">{t('desktop.settings.cache_note')}</p>}
      </section>

      <section className="card">
        <div className="card-header">
          <h2>{t('logs.settings_title')}</h2>
        </div>
        <p className="muted">{t('logs.settings_hint')}</p>
        <div className="actions">
          <button type="button" onClick={() => navigate('/settings/logs')}>
            {t('logs.settings_button')}
          </button>
        </div>
      </section>

      <section className="card">
        <div className="card-header">
          <h2>{t('folders.title')}</h2>
          <span className="muted small">{t('folders.count').replace('{n}', String(folders.length))}</span>
        </div>
        {folders.length === 0 ? (
          <p className="muted">{t('folders.empty')}</p>
        ) : (
          <ul className="folder-list">
            {folders.map((f) => (
              <li key={f.path}>
                <span className="mono">{f.path}</span>
                {f.semantic_path ? <span className="muted small">{f.semantic_path}</span> : null}
              </li>
            ))}
          </ul>
        )}
        <p className="muted small">{t('folders.hint')}</p>
      </section>

      <DesktopTokens />

      {isDesktop() && <DesktopSettingsCard />}

      <section className="card">
        <div className="card-header">
          <h2>{t('about.title')}</h2>
          <button type="button" onClick={() => void load()}>
            {t('common.refresh')}
          </button>
        </div>
        <dl className="kv">
          <dt>{t('about.version')}</dt>
          <dd>{diag?.version || t('about.dev')}</dd>
          <dt>{t('about.db_size')}</dt>
          <dd>
            {dbSize ? (
              <>
                {formatSize(dbSize.total)}
                {dbSize.cache !== undefined ? (
                  <span className="muted small">
                    {' '}
                    （{t('about.db_business')} {formatSize(dbSize.business)} · {t('about.db_cache')}{' '}
                    {formatSize(dbSize.cache)}）
                  </span>
                ) : null}
              </>
            ) : (
              '—'
            )}
          </dd>
          <dt>{t('about.task_records')}</dt>
          <dd>
            {t('about.download_short')} {sumCounts(diag?.downloads)} · {t('about.upload_short')}{' '}
            {sumCounts(diag?.uploads)}
          </dd>
          <dt>{t('about.fnos_api')}</dt>
          <dd>{diag ? (diag.fnos_available ? t('about.available') : t('about.unavailable_dev')) : '—'}</dd>
        </dl>

        <h3>{t('about.recent_errors')}</h3>
        {!diag || diag.recent_failures.length === 0 ? (
          <p className="muted">{t('about.no_failures')}</p>
        ) : (
          <table className="table">
            <thead>
              <tr>
                <th>{t('about.th_kind')}</th>
                <th>{t('about.th_id')}</th>
                <th>{t('about.th_code')}</th>
                <th>{t('about.th_desc')}</th>
              </tr>
            </thead>
            <tbody>
              {diag.recent_failures.map((f) => (
                <tr key={`${f.kind}-${f.id}`}>
                  <td>{kindLabel(f.kind, t)}</td>
                  <td className="mono">{f.id}</td>
                  <td className="mono">{f.error_code || '—'}</td>
                  <td>{f.error_message || '—'}</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </section>

      {dirPickerOpen && (
        <ServerBrowser
          mode="dir"
          title={t('settings.pick_dir_dialog')}
          onClose={() => setDirPickerOpen(false)}
          onPick={(paths) => {
            setDirPickerOpen(false)
            if (paths[0]) editUser('download_dir', paths[0])
          }}
        />
      )}
    </>
  )
}

function sumCounts(counts: Record<string, number> | undefined): number {
  if (!counts) return 0
  let total = 0
  for (const n of Object.values(counts)) total += n
  return total
}
