import { useCallback, useEffect, useRef, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { ApiError, apiDelete, apiGetQuiet, apiPost } from '../api'
import { ChevronLeft, RefreshIcon, TrashIcon } from '../components/icons'
import { dateText } from '../dates'
import { formatSize } from '../files'
import { getLang, makeT } from '../i18n'
import { reportCacheAlerts } from '../cacheAlerts'
import {
  cacheStatusKey,
  cacheUpdatedAt,
  canCleanLegacyCache,
  legacyCleanupBytes,
  type CacheStatus,
  type CacheStatusItem,
} from '../settings'
import { notify, notifyError } from '../toast'

// CacheManager is the settings subpage at /settings/cache. It lists one row
// per share that is favorited or has cached rows — imported cache can outlive
// its favorite — and lets the user re-crawl or clear one share at a time. The
// page follows a running crawl with a quiet status poll until every share has
// stopped.
export default function CacheManager() {
  const t = makeT(getLang())
  const navigate = useNavigate()
  const [status, setStatus] = useState<CacheStatus | null>(null)
  const [loading, setLoading] = useState(true)
  const [busy, setBusy] = useState('')
  // ask holds the share whose refresh is being decided: the button opens a
  // dialog first, because "refresh" now means either a full re-crawl or a
  // continuation that only fetches what an earlier pass never got.
  const [ask, setAsk] = useState<CacheStatusItem | null>(null)
  // A poll never piles up: a read still in flight skips the next tick. An
  // explicit reload after an action passes fresh, so it is never skipped and
  // invalidates any older response still in flight.
  const inFlight = useRef(false)
  const latest = useRef(0)

  const load = useCallback(async (fresh = false) => {
    if (inFlight.current && !fresh) return
    const mine = ++latest.current
    inFlight.current = true
    try {
      const next = await apiGetQuiet<CacheStatus>('share-cache/status?all=1')
      if (mine === latest.current) {
        // A crawl that ended while this page was polling only changes a table
        // cell; report it so the failure or interruption also reaches the
        // message center.
        reportCacheAlerts(next, makeT(getLang()))
        setStatus(next)
      }
    } catch {
      // Keep the rows already on screen: a failed poll must not blank the
      // table, and the next tick tries again while a crawl is running.
    } finally {
      if (mine === latest.current) {
        inFlight.current = false
        setLoading(false)
      }
    }
  }, [])

  useEffect(() => {
    void load(true)
  }, [load])

  const items = status?.items ?? []
  const crawling = items.some((item) => item.crawling)
  const legacy = status?.cache?.legacy
  const legacyRunning = legacy?.running ?? false
  const canCleanLegacy = canCleanLegacyCache(status?.cache)
  useEffect(() => {
    if (!crawling && !legacyRunning) return
    const timer = window.setInterval(() => void load(), 2000)
    return () => window.clearInterval(timer)
  }, [crawling, legacyRunning, load])

  // A cleanup finishes in a background task, so the completion message comes
  // from the transition the status poll observes, not from the POST response.
  const legacyWasRunning = useRef(false)
  useEffect(() => {
    if (legacyWasRunning.current && !legacyRunning && legacy?.cleaned) {
      notify(
        t('cache.legacy_done').replace('{size}', formatSize(legacyCleanupBytes(legacy))),
        'info',
      )
    }
    legacyWasRunning.current = legacyRunning
  }, [legacyRunning, legacy, t])

  // refresh sends the mode the dialog picked. "resume" keeps every directory
  // that is still inside the cache TTL and fetches only the folders the last
  // pass never reached, so an interrupted crawl can be continued.
  async function refresh(item: CacheStatusItem, mode: 'full' | 'resume') {
    const name = item.share_title || item.share_id
    setAsk(null)
    setBusy(item.share_id)
    try {
      await apiPost('share-cache/rebuild', { share_id: item.share_id, mode })
      notify(
        mode === 'resume'
          ? t('cache.resume_started').replace('{name}', name)
          : t('cache.refresh_started').replace('{name}', name),
        'info',
      )
      await load(true)
    } catch (e) {
      if (!(e instanceof ApiError)) notifyError((e as Error).message)
    } finally {
      setBusy('')
    }
  }

  async function clear(item: CacheStatusItem) {
    const name = item.share_title || item.share_id
    if (!window.confirm(t('cache.clear_one_confirm').replace('{name}', name))) return
    setBusy(item.share_id)
    try {
      await apiDelete(`share-cache?share_id=${encodeURIComponent(item.share_id)}`)
      notify(t('cache.cleared_one').replace('{name}', name), 'info')
      await load(true)
    } catch (e) {
      if (!(e instanceof ApiError)) notifyError((e as Error).message)
    } finally {
      setBusy('')
    }
  }

  // cleanLegacy removes the pre-split tables from the business database. The
  // confirmation spells out that PIKPAK_CACHE_DB=off loses the old snapshot.
  async function cleanLegacy() {
    if (!legacy) return
    const size = formatSize(legacyCleanupBytes(legacy))
    if (!window.confirm(t('cache.legacy_confirm').replace('{size}', size))) return
    setBusy('legacy')
    try {
      const result = await apiPost<{ started?: boolean; freed_bytes?: number }>(
        'share-cache/legacy-cleanup',
        {},
      )
      if (result?.started) {
        notify(t('cache.legacy_started'), 'info')
      } else {
        notify(
          t('cache.legacy_done').replace('{size}', formatSize(result?.freed_bytes ?? 0)),
          'info',
        )
      }
      await load(true)
    } catch (e) {
      if (!(e instanceof ApiError)) notifyError((e as Error).message)
    } finally {
      setBusy('')
    }
  }

  return (
    <section className="card">
      <div className="card-header">
        <div className="fm-nav cache-manager-head">
          <button
            className="icon-btn"
            type="button"
            title={t('cache.back')}
            aria-label={t('cache.back')}
            onClick={() => navigate('/settings')}
          >
            <ChevronLeft />
          </button>
          <h2>{t('cache.manage_title')}</h2>
        </div>
      </div>
      <p className="muted">{t('cache.manage_hint')}</p>
      {legacy ? (
        <div className="cache-legacy">
          <div>
            <strong>{t('cache.legacy_title')}</strong>
            <p className="muted small">
              {legacy.rows > 0
                ? t('cache.legacy_hint')
                    .replace('{size}', formatSize(legacy.reclaimable_bytes))
                    .replace('{rows}', legacy.rows.toLocaleString())
                : legacy.freed_bytes
                  ? t('cache.legacy_done').replace('{size}', formatSize(legacy.freed_bytes))
                  : t('cache.legacy_none')}
            </p>
            {legacy.last_error ? <p className="cache-error small">{legacy.last_error}</p> : null}
          </div>
          <button
            type="button"
            disabled={!canCleanLegacy || legacy.running || busy !== ''}
            onClick={() => void cleanLegacy()}
          >
            {legacy.running ? t('cache.legacy_running') : t('cache.legacy_button')}
          </button>
        </div>
      ) : null}
      {loading ? (
        <p className="muted">{t('common.loading')}</p>
      ) : items.length === 0 ? (
        <p className="muted">{t('cache.empty')}</p>
      ) : (
        <table className="table">
          <thead>
            <tr>
              <th>{t('cache.th_title')}</th>
              <th>{t('cache.th_updated')}</th>
              <th>{t('cache.dirs')}</th>
              <th>{t('cache.entries')}</th>
              <th>{t('cache.th_status')}</th>
              <th>{t('cache.th_actions')}</th>
            </tr>
          </thead>
          <tbody>
            {items.map((item) => {
              const name = item.share_title || item.share_id
              const statusKey = cacheStatusKey(item)
              return (
                <tr key={item.share_id}>
                  <td>
                    <span>{name}</span>
                    {!item.favorited && <span className="cache-tag">{t('cache.not_favorited')}</span>}
                    {item.owner ? <div className="muted small">{item.owner}</div> : null}
                  </td>
                  <td className="muted small">
                    {cacheUpdatedAt(item) ? dateText(cacheUpdatedAt(item)) : t('cache.never')}
                  </td>
                  <td className="mono">{item.dirs.toLocaleString()}</td>
                  <td className="mono">{item.entries.toLocaleString()}</td>
                  <td className="small">
                    {statusKey === 'cache.indexing' ? (
                      <span className="muted">
                        {t('cache.indexing')
                          .replace('{folders}', String(item.folders_done))
                          .replace('{entries}', String(item.entries_done))}
                      </span>
                    ) : statusKey === 'cache.status_error' ? (
                      <>
                        <span className="cache-error">
                          {t('cache.status_error').replace('{error}', item.error)}
                        </span>
                        {item.next_retry_at ? (
                          <div className="muted small">
                            {t('cache.retry_at').replace('{time}', dateText(item.next_retry_at))}
                          </div>
                        ) : null}
                      </>
                    ) : statusKey === 'cache.status_partial' ? (
                      <span className="cache-partial">{t('cache.status_partial')}</span>
                    ) : (
                      <span className="muted">{t(statusKey)}</span>
                    )}
                  </td>
                  <td>
                    <div className="actions">
                      <button
                        className="icon-btn"
                        type="button"
                        disabled={item.crawling || !item.favorited || busy !== ''}
                        title={item.favorited ? t('cache.refresh_title') : t('cache.not_favorited')}
                        aria-label={t('cache.refresh_title')}
                        onClick={() => setAsk(item)}
                      >
                        <RefreshIcon />
                      </button>
                      <button
                        className="icon-btn"
                        type="button"
                        disabled={busy !== ''}
                        title={t('cache.clear_one_title')}
                        aria-label={t('cache.clear_one_title')}
                        onClick={() => void clear(item)}
                      >
                        <TrashIcon />
                      </button>
                    </div>
                  </td>
                </tr>
              )
            })}
          </tbody>
        </table>
      )}
      {ask && (
        <div className="modal-backdrop" onClick={() => setAsk(null)}>
          <div
            className="modal"
            role="dialog"
            aria-modal="true"
            aria-label={t('cache.refresh_ask_title').replace('{name}', ask.share_title || ask.share_id)}
            onClick={(e) => e.stopPropagation()}
          >
            <h2>{t('cache.refresh_ask_title').replace('{name}', ask.share_title || ask.share_id)}</h2>
            <p className="muted">{t('cache.refresh_ask_body')}</p>
            <div className="actions">
              <button type="button" onClick={() => void refresh(ask, 'resume')}>
                {t('cache.refresh_missing')}
              </button>
              <button type="button" onClick={() => void refresh(ask, 'full')}>
                {t('cache.refresh_all')}
              </button>
              <button type="button" onClick={() => setAsk(null)}>
                {t('common.cancel')}
              </button>
            </div>
          </div>
        </div>
      )}
    </section>
  )
}