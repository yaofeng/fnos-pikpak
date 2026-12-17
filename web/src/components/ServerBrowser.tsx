import { useCallback, useEffect, useState } from 'react'
import { ApiError, apiGet } from '../api'
import { formatSize } from '../files'
import { getLang, makeT } from '../i18n'
import {
  joinServerPath,
  parentOf,
  sortBrowserEntries,
  togglePicked,
  type FSItem,
} from '../serverBrowser'

type Root = { path: string; semantic_path?: string }

type Props = {
  mode: 'dir' | 'files'
  title: string
  onPick: (paths: string[]) => void
  onClose: () => void
}

// ServerBrowser replaces the fnOS host picker on the desktop client: it walks
// the server's granted folders through /api/fs/folders and /api/fs/list and
// never falls back to window.prompt.
export default function ServerBrowser({ mode, title, onPick, onClose }: Props) {
  const t = makeT(getLang())
  const [roots, setRoots] = useState<Root[]>([])
  const [currentPath, setCurrentPath] = useState('')
  const [items, setItems] = useState<FSItem[]>([])
  const [selected, setSelected] = useState<string[]>([])
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')

  useEffect(() => {
    let alive = true
    apiGet<{ items: Root[] }>('fs/folders')
      .then((res) => {
        if (alive) setRoots(res.items ?? [])
      })
      .catch((err) => {
        if (alive) setError(err instanceof ApiError ? err.message : String(err))
      })
    return () => {
      alive = false
    }
  }, [])

  const openDir = useCallback(async (dir: string) => {
    setCurrentPath(dir)
    setSelected([])
    setLoading(true)
    setError('')
    try {
      const res = await apiGet<{ path: string; items: FSItem[] }>(
        'fs/list?path=' + encodeURIComponent(dir),
      )
      setItems(sortBrowserEntries(res.items ?? []))
    } catch (err) {
      setItems([])
      setError(err instanceof ApiError ? err.message : String(err))
    } finally {
      setLoading(false)
    }
  }, [])

  const parent = currentPath ? parentOf(currentPath) : null

  return (
    <div className="modal-backdrop" onClick={onClose}>
      <div
        className="modal server-browser-modal"
        role="dialog"
        aria-modal="true"
        aria-label={title}
        onClick={(e) => e.stopPropagation()}
      >
        <div className="card-header">
          <h2>{title}</h2>
          <div className="actions">
            <button
              type="button"
              disabled={!currentPath || parent === null}
              onClick={() => {
                if (parent !== null) void openDir(parent)
              }}
            >
              {t('serverBrowser.up')}
            </button>
            <button type="button" onClick={onClose}>
              {t('serverBrowser.close')}
            </button>
          </div>
        </div>

        <p className="muted small mono">{currentPath || t('serverBrowser.roots')}</p>
        <div className="server-browser-roots">
          {roots.map((r) => (
            <button key={r.path} type="button" onClick={() => void openDir(r.path)}>
              {r.semantic_path || r.path}
            </button>
          ))}
        </div>

        {error && <p className="error">{error}</p>}
        {loading ? (
          <p className="muted">{t('serverBrowser.loading')}</p>
        ) : currentPath === '' ? (
          <p className="muted small">{t('serverBrowser.path_hint')}</p>
        ) : items.length === 0 ? (
          <p className="muted">{t('serverBrowser.empty')}</p>
        ) : (
          <ul className="server-browser-list">
            {items.map((item) => {
              const full = joinServerPath(currentPath, item.name)
              if (item.is_dir) {
                return (
                  <li key={full}>
                    <button type="button" className="link" onClick={() => void openDir(full)}>
                      {item.name}
                    </button>
                  </li>
                )
              }
              if (mode === 'files') {
                return (
                  <li key={full}>
                    <label>
                      <input
                        type="checkbox"
                        checked={selected.includes(full)}
                        onChange={() => setSelected(togglePicked(selected, full))}
                      />
                      <span>{item.name}</span>
                      <span className="muted small"> {formatSize(item.size)}</span>
                    </label>
                  </li>
                )
              }
              return (
                <li key={full} className="muted">
                  {item.name}
                </li>
              )
            })}
          </ul>
        )}

        <div className="actions server-browser-actions">
          {mode === 'files' ? (
            <button
              type="button"
              className="primary"
              disabled={selected.length === 0}
              onClick={() => onPick(selected)}
            >
              {t('serverBrowser.pick_files').replace('{n}', String(selected.length))}
            </button>
          ) : (
            <button
              type="button"
              className="primary"
              disabled={!currentPath}
              onClick={() => onPick([currentPath])}
            >
              {t('serverBrowser.pick_dir')}
            </button>
          )}
        </div>
      </div>
    </div>
  )
}