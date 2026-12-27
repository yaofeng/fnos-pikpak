import { Fragment, useCallback, useEffect, useRef, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { ApiError, apiGetQuiet } from '../api'
import { ChevronLeft, RefreshIcon } from '../components/icons'
import { dateText } from '../dates'
import { getLang, makeT } from '../i18n'
import {
  appendLogPage,
  buildLogsQuery,
  logPageSize,
  traceTaskFilters,
  type LogEntry,
  type LogFilters,
  type LogPage,
} from '../logs'
import { notifyError } from '../toast'

const levels = ['', 'ERROR', 'WARN', 'INFO', 'DEBUG'] as const

const emptyFilters: LogFilters = { level: '', q: '', request_id: '', task_id: '' }

// LogsPage is the Settings → Logs subpage at /settings/logs. Every row comes
// from GET /api/logs, which is always scoped to the signed-in user and the
// last 7 days by the server; the page only adds filters and paging.
export default function LogsPage() {
  const t = makeT(getLang())
  const navigate = useNavigate()
  const [draft, setDraft] = useState<LogFilters>(emptyFilters)
  const [applied, setApplied] = useState<LogFilters>(emptyFilters)
  const [entries, setEntries] = useState<LogEntry[]>([])
  const [nextBefore, setNextBefore] = useState<number | null>(null)
  const [loading, setLoading] = useState(true)
  const [loadingMore, setLoadingMore] = useState(false)
  const [expanded, setExpanded] = useState<number | null>(null)
  const newest = useRef(0)

  const load = useCallback(async (filters: LogFilters, replace: boolean, beforeId?: number) => {
    const mine = ++newest.current
    if (!replace) setLoadingMore(true)
    try {
      const page = await apiGetQuiet<LogPage>(buildLogsQuery(filters, beforeId, logPageSize))
      if (mine !== newest.current) return
      const items = page?.items ?? []
      setEntries((current) => appendLogPage(current, { ...page, items }, replace))
      const last = items.length > 0 ? items[items.length - 1].id : undefined
      const canPage = !filters.request_id?.trim() && items.length === logPageSize && page?.next_before_id
      setNextBefore(canPage ? (page.next_before_id ?? last ?? null) : null)
    } catch (e) {
      if (mine !== newest.current) return
      if (!(e instanceof ApiError)) notifyError((e as Error).message)
    } finally {
      if (mine === newest.current) {
        setLoading(false)
        setLoadingMore(false)
      }
    }
  }, [])

  useEffect(() => {
    void load(applied, true)
  }, [applied, load])

  function search() {
    setExpanded(null)
    setApplied({ ...draft })
  }

  function reset() {
    setExpanded(null)
    setDraft(emptyFilters)
    setApplied(emptyFilters)
  }

  function traceRequest(requestId: string) {
    const next = { ...emptyFilters, request_id: requestId }
    setExpanded(null)
    setDraft(next)
    setApplied(next)
  }

  function traceTask(taskId: string) {
    const next = traceTaskFilters(draft, taskId)
    setExpanded(null)
    setDraft(next)
    setApplied(next)
  }

  function refresh() {
    void load(applied, true)
  }

  const timeline = Boolean(applied.request_id?.trim())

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
          <h2>{t('logs.title')}</h2>
        </div>
        <button
          className="icon-btn"
          type="button"
          title={t('logs.refresh')}
          aria-label={t('logs.refresh')}
          onClick={refresh}
        >
          <RefreshIcon />
        </button>
      </div>
      <p className="muted">{t('logs.hint')}</p>

      <form
        className="logs-filters"
        onSubmit={(e) => {
          e.preventDefault()
          search()
        }}
      >
        <label className="field">
          <span>{t('logs.level')}</span>
          <select
            value={draft.level ?? ''}
            onChange={(e) => setDraft({ ...draft, level: e.target.value })}
          >
            {levels.map((level) => (
              <option key={level || 'all'} value={level}>
                {level || t('logs.level_all')}
              </option>
            ))}
          </select>
        </label>
        <label className="field">
          <span>{t('logs.keyword')}</span>
          <input
            value={draft.q ?? ''}
            placeholder={t('logs.keyword_placeholder')}
            onChange={(e) => setDraft({ ...draft, q: e.target.value })}
          />
        </label>
        <label className="field">
          <span>{t('logs.request_id')}</span>
          <input
            className="mono"
            value={draft.request_id ?? ''}
            placeholder={t('logs.request_id_placeholder')}
            onChange={(e) => setDraft({ ...draft, request_id: e.target.value })}
          />
        </label>
        <label className="field">
          <span>{t('logs.task_id')}</span>
          <input
            className="mono"
            value={draft.task_id ?? ''}
            placeholder={t('logs.task_id_placeholder')}
            onChange={(e) => setDraft({ ...draft, task_id: e.target.value })}
          />
        </label>
        <div className="actions">
          <button type="submit">{t('logs.search')}</button>
          <button type="button" onClick={reset}>
            {t('logs.reset')}
          </button>
        </div>
      </form>

      {timeline ? (
        <p className="muted small">
          {t('logs.timeline_hint').replace('{id}', applied.request_id?.trim() ?? '')}
        </p>
      ) : null}

      {loading ? (
        <p className="muted">{t('common.loading')}</p>
      ) : entries.length === 0 ? (
        <p className="muted">{t('logs.empty')}</p>
      ) : (
        <div className="cache-table-wrap">
          <table className="table logs-table">
            <thead>
              <tr>
                <th>{t('logs.th_time')}</th>
                <th>{t('logs.th_level')}</th>
                <th>{t('logs.th_event')}</th>
                <th>{t('logs.th_request')}</th>
              </tr>
            </thead>
            <tbody>
              {entries.map((entry) => {
                const open = expanded === entry.id
                const taskId = typeof entry.fields?.task_id === 'string' ? entry.fields.task_id : ''
                const requestId = entry.request_id || ''
                return (
                  <Fragment key={entry.id}>
                    <tr
                      className="logs-row"
                      onClick={() => setExpanded(open ? null : entry.id)}
                    >
                      <td className="muted small logs-nowrap">{dateText(entry.ts)}</td>
                      <td>
                        <span className={`logs-level logs-level-${entry.level.toLowerCase()}`}>
                          {entry.level}
                        </span>
                      </td>
                      <td>{entry.msg}</td>
                      <td className="mono small">
                        {requestId ? (
                          <button
                            type="button"
                            className="logs-link"
                            title={t('logs.trace_request')}
                            onClick={(e) => {
                              e.stopPropagation()
                              traceRequest(requestId)
                            }}
                          >
                            {requestId}
                          </button>
                        ) : (
                          '—'
                        )}
                        {taskId ? <div className="muted">{taskId}</div> : null}
                      </td>
                    </tr>
                    {open ? (
                      <tr className="logs-detail-row">
                        <td colSpan={4}>
                          <div className="logs-detail">
                            <div>
                              <span className="muted small">{t('logs.th_time')}: </span>
                              <span className="mono small">{entry.ts}</span>
                            </div>
                            {taskId ? (
                              <div>
                                <span className="muted small">task_id: </span>
                                <button
                                  type="button"
                                  className="logs-link mono small"
                                  onClick={() => traceTask(taskId)}
                                >
                                  {taskId}
                                </button>
                              </div>
                            ) : null}
                            {Object.keys(entry.fields ?? {}).length > 0 ? (
                              <pre className="logs-fields">
                                {JSON.stringify(entry.fields, null, 2)}
                              </pre>
                            ) : null}
                          </div>
                        </td>
                      </tr>
                    ) : null}
                  </Fragment>
                )
              })}
            </tbody>
          </table>
        </div>
      )}

      {nextBefore !== null && !timeline ? (
        <div className="actions">
          <button
            type="button"
            disabled={loadingMore}
            onClick={() => void load(applied, false, nextBefore)}
          >
            {loadingMore ? t('common.loading') : t('logs.load_more')}
          </button>
        </div>
      ) : null}
    </section>
  )
}
