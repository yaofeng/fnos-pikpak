import { useCallback, useEffect, useMemo, useRef, useState, type MouseEvent } from 'react'
import StatusBar from '../components/StatusBar'
import { ApiError, apiGet, apiGetQuiet, apiPatch, apiPost, basePath } from '../api'
import { accountLabel } from '../accounts'
import { downloadErrorMessage, markActionLabel, markDownloads, queueDownloads } from '../downloads'
import { useAccounts } from '../AccountContext'
import AccountSwitcher from '../components/AccountSwitcher'
import Breadcrumb from '../components/Breadcrumb'
import FileGrid from '../components/FileGrid'
import FileTable from '../components/FileTable'
import ImageViewer from '../components/ImageViewer'
import DrivePlayer from '../components/DrivePlayer'
import ServerBrowser from '../components/ServerBrowser'
import { pickerMode } from '../desktop'
import {
  UpIcon,
  FolderIcon,
  DownloadIcon,
  DownloadedIcon,
  FolderPlusIcon,
  GridIcon,
  ListIcon,
  MoreIcon,
  RefreshIcon,
  SearchIcon,
  SortIcon,
  TrashIcon,
  UploadIcon,
} from '../components/icons'
import { askPath, hostAvailable, pickFiles } from '../fnosSdk'
import { deletePlan, type DeleteMode } from '../deleteFlow'
import { dropPrefix, readDir, writeDir } from '../dirCache'
import { cacheKeys } from '../listCache'
import { notify, notifyError } from '../toast'
import { promptAction } from '../dialog'
import { useFileSelection } from '../useFileSelection'
import { useMarquee } from '../useMarquee'
import {
  filterFiles,
  filesQuery,
  groupByAccount,
  isFolder,
  isImage,
  isVideo,
  mergeFolderRows,
  openAction,
  sortFiles,
  thumbPath,
  type FileItem,
  type KindFilter,
  type SortDir,
  type SortKey,
} from '../files'
import { getLang, makeT } from '../i18n'

type AccountError = { account_id: string; account_name?: string; error: string }
type Page = { items: FileItem[]; next_page_token: string; account_errors?: AccountError[] }
type Crumb = { id: string; name: string }
type CachedList = { items: FileItem[]; token: string; accountErrors?: AccountError[] }

// withAccount scopes a request path to one account: the server resolves an
// empty id to the caller's default, so unbound-in-flight pages just omit it.
function withAccount(path: string, accountId: string): string {
  return accountId ? `${path}?account=${encodeURIComponent(accountId)}` : path
}

export default function Files() {
  const lang = getLang()
  const t = useMemo(() => makeT(lang), [lang])
  const { accounts, byId, currentId: accountId, scope, setCurrent } = useAccounts()
  // 'all' is the merged view: one listing across every account, walked by
  // path names because folder ids only mean something inside one account.
  const merged = scope === 'all'
  const [stack, setStack] = useState<Crumb[]>([])
  const folderId = stack.length ? stack[stack.length - 1].id : ''
  // The merged listing address: crumb names JSON-packed so a name containing
  // '/' cannot read as two levels in the cache key.
  const folderKey = merged ? `path:${JSON.stringify(stack.map((c) => c.name))}` : folderId

  const [items, setItems] = useState<FileItem[]>([])
  const [token, setToken] = useState('')
  const [loading, setLoading] = useState(false)
  // Accounts whose page of a merged listing failed; single-account listings
  // leave it empty.
  const [accountErrors, setAccountErrors] = useState<AccountError[]>([])

  const [view, setView] = useState<'list' | 'grid'>('grid')
  const [q, setQ] = useState('')
  const [kind, setKind] = useState<KindFilter>('all')
  const [sortKey, setSortKey] = useState<SortKey>('name')
  const [sortDir, setSortDir] = useState<SortDir>('asc')

  const [menu, setMenu] = useState<{ x: number; y: number; file: FileItem | null } | null>(null)
  const [move, setMove] = useState<{ mode: 'move' | 'copy'; ids: string[] } | null>(null)
  // Ids waiting on the delete dialog, which asks 移入回收站 or 永久删除.
  const [removeAsk, setRemoveAsk] = useState<string[] | null>(null)
  const [busy, setBusy] = useState(false)
  const [playing, setPlaying] = useState<FileItem | null>(null)
  // viewing holds the image overlay's starting row and the rows it may cycle
  // through (the current filtered/sorted listing).
  const [viewing, setViewing] = useState<{ startId: string; items: FileItem[] } | null>(null)
  const [uploadPickerOpen, setUploadPickerOpen] = useState(false)

  const reqId = useRef(0)
  // Folder keys with a refreshQuiet attempt in flight, so re-runs of the
  // folder effect on the same stale entry do not stack duplicate page-1
  // requests for the listing already being refreshed.
  const quietInFlight = useRef(new Set<string>())
  const itemsRef = useRef<FileItem[]>([])
  const sentinel = useRef<HTMLDivElement | null>(null)
  const dragged = useRef<FileItem | null>(null)
  // The scope the current listing came from; the switch effect below uses
  // the delta to own the render in which the scope changed.
  const prevScope = useRef(scope)

  // Merged mode folds same-name folders into one row before render — table
  // and grid share this one deduped source (跨页同名目录也合并：去重吃的是
  // 累计已加载 items). Single-account listings pass through untouched.
  const visible = merged ? mergeFolderRows(items) : items
  // Only duplicate names need a visible account suffix in the merged view.
  const duplicateNames = useMemo(() => {
    const duplicates = new Set<string>()
    if (merged) {
      const seen = new Set<string>()
      for (const file of items) {
        if (isFolder(file)) continue
        if (seen.has(file.name)) duplicates.add(file.name)
        seen.add(file.name)
      }
    }
    return duplicates
  }, [items, merged])
  function accountSuffix(file: FileItem) {
    if (isFolder(file) || !duplicateNames.has(file.name)) return ''
    return `@${accountLabel(byId, file.account_id, file.account_name, lang)}`
  }
  const shown = sortFiles(filterFiles(visible, q, kind), sortKey, sortDir)
  // Selection is by list position, like the Finder: click selects one,
  // Command/Control adds or removes, Shift takes the range, and a drag on the
  // background rubber-bands over whatever it touches. Declared before the
  // effects below so they can clear it in their dependency arrays.
  const {
    ids: selectedIds,
    selected,
    select,
    hitTest,
    selectAll,
    clear: clearSelection,
  } = useFileSelection(shown.map((f) => f.id))
  const { box: bodyRef, rect: marqueeRect, onMouseDown: startMarquee } = useMarquee({ onHits: hitTest })

  const fetchPage = useCallback(
    async (pageToken: string, reset: boolean) => {
      const id = ++reqId.current
      setLoading(true)
      // filesQuery emits the scope's account/seg/parent_id/kind pairs; limit
      // and the pagination token append after it, keeping the single-account
      // parameter set identical to 2.0.0's.
      const params = new URLSearchParams({ limit: '100' })
      if (pageToken) params.set('page_token', pageToken)
      const query = `${filesQuery(scope, stack.map((c) => c.name), folderId, kind)}&${params.toString()}`
      try {
        const page = await apiGet<Page>(`files?${query}`)
        if (id !== reqId.current) return
        const nextItems = reset ? page.items : [...itemsRef.current, ...page.items]
        itemsRef.current = nextItems
        const nextToken = page.next_page_token || ''
        const nextErrors = page.account_errors ?? []
        setItems(nextItems)
        setToken(nextToken)
        setAccountErrors(nextErrors)
        writeDir<CachedList>(cacheKeys.files(scope, folderKey, kind), {
          items: nextItems,
          token: nextToken,
          accountErrors: nextErrors,
        })
      } catch (e) {
        // The api layer already reported the ApiError itself; re-reporting it
        // here would double-count the failure in the notification history.
        if (id === reqId.current && !(e instanceof ApiError)) notifyError((e as Error).message)
        // A stale request must not blank what a newer one already rendered.
        if (id === reqId.current && reset) setItems([])
      } finally {
        if (id === reqId.current) setLoading(false)
      }
    },
    [scope, stack, folderId, folderKey, kind],
  )

  // refreshQuiet is the stale-hit background refresh: one page-1 request that
  // replaces the whole listing exactly like fetchPage('', true) on success —
  // same URL, cache write, items/token/accountErrors update — but quiet: the
  // loading flag stays off so the replayed rows never blank, and a failure
  // warns (the cached rows stay put) instead of erroring. It uses the quiet
  // request so the api layer does not toast the failure itself. Bumping
  // reqId discards both this response and any fetchPage it superseded; the
  // guarded setLoading(false) in finally only clears a flag a superseded
  // fetchPage can no longer clear itself.
  const refreshQuiet = useCallback(
    async (key: string) => {
      if (quietInFlight.current.has(key)) return
      quietInFlight.current.add(key)
      const id = ++reqId.current
      const params = new URLSearchParams({ limit: '100' })
      const query = `${filesQuery(scope, stack.map((c) => c.name), folderId, kind)}&${params.toString()}`
      try {
        const page = await apiGetQuiet<Page>(`files?${query}`)
        if (id !== reqId.current) return
        const nextToken = page.next_page_token || ''
        const nextErrors = page.account_errors ?? []
        itemsRef.current = page.items
        setItems(page.items)
        setToken(nextToken)
        setAccountErrors(nextErrors)
        writeDir<CachedList>(key, { items: page.items, token: nextToken, accountErrors: nextErrors })
      } catch (e) {
        if (id === reqId.current)
          notify(
            t('cache.refresh_failed'),
            'warn',
            e instanceof ApiError ? e.detail : (e as Error).message,
          )
      } finally {
        if (id === reqId.current) setLoading(false)
        quietInFlight.current.delete(key)
      }
    },
    [scope, stack, folderId, kind, t],
  )

  useEffect(() => {
    // The switch effect below owns the render in which the scope changed:
    // it refetches from the root, so the pre-switch folder request is skipped
    // rather than sent (a foreign parent id would only 404).
    if (prevScope.current !== scope) return
    clearSelection()
    // Coming back to a folder shows the listing it had; 刷新 and the mutation
    // paths replace it. Keys carry the scope, so a cached listing can never
    // be another scope's rows. A fresh hit paints the stored rows with no
    // request at all; a stale one paints them too, then quietly re-fetches
    // page 1 behind them.
    const key = cacheKeys.files(scope, folderKey, kind)
    const cached = readDir<CachedList>(key)
    if (cached) {
      const { items: cachedItems, token: cachedToken, accountErrors: cachedErrors } = cached.entry.value
      itemsRef.current = cachedItems
      setItems(cachedItems)
      setToken(cachedToken)
      // Per-account failures belong to the cached listing: replaying its rows
      // without them would hide that some accounts' files are missing.
      setAccountErrors(cachedErrors ?? [])
      // Entries written before accountErrors was stored cannot say which
      // accounts failed, so revalidate them quietly once instead of trusting
      // them as fresh.
      if (cached.fresh && Array.isArray(cachedErrors)) {
        // A fresh hit owns the render outright: orphan any request still in
        // flight for the folder we left — its response would otherwise pass
        // the reqId guard and paint that folder's rows and token into this
        // view — and settle the loading flag it was holding, which nothing
        // else clears once it is superseded.
        reqId.current++
        setLoading(false)
      } else {
        // The stale path gets the same orphaning from refreshQuiet's own
        // reqId bump the moment it starts.
        void refreshQuiet(key)
      }
      return
    }
    itemsRef.current = []
    setItems([])
    setToken('')
    void fetchPage('', true)
  }, [fetchPage, refreshQuiet, scope, folderKey, kind, clearSelection])

  useEffect(() => {
    const el = sentinel.current
    if (!el) return
    const obs = new IntersectionObserver(
      (entries) => {
        if (entries[0]?.isIntersecting && token && !loading) void fetchPage(token, false)
      },
      { rootMargin: '200px' },
    )
    obs.observe(el)
    return () => obs.disconnect()
  }, [token, loading, fetchPage])

  useEffect(() => {
    if (!menu) return
    // openMore stops the opening click from propagating here, so this
    // listener only sees subsequent clicks.
    const close = () => setMenu(null)
    window.addEventListener('click', close)
    return () => window.removeEventListener('click', close)
  }, [menu])

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const target = e.target as HTMLElement | null
      if (target && (target.tagName === 'INPUT' || target.tagName === 'TEXTAREA' || target.tagName === 'SELECT')) return
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'a') {
        e.preventDefault()
        selectAll()
        return
      }
      if (e.key === 'Escape') clearSelection()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [selectAll, clearSelection])

  // Switching scopes changes whose files everything is: drop this page's
  // dirCache entries, go back to the drive root with nothing selected, and
  // refetch. Trash keeps its own listCache key, which already carries the
  // scope, so it is not touched. The folder effect skips this same
  // render (prevScope delta), so only this root request goes out; the reqId
  // guard still drops anything stale.
  useEffect(() => {
    if (prevScope.current === scope) return
    prevScope.current = scope
    dropPrefix('files:')
    setStack([])
    itemsRef.current = []
    setItems([])
    setToken('')
    setAccountErrors([])
    clearSelection()
    void fetchPage('', true)
  }, [scope, fetchPage, clearSelection])

  function openFile(f: FileItem) {
    switch (openAction(f)) {
      case 'folder':
        // Merged rows carry no folder id that means anything across accounts:
        // the pushed crumb holds the name only, and the names are the path.
        setStack((prev) => [...prev, merged ? { id: '', name: f.name } : { id: f.id, name: f.name }])
        setQ('')
        return
      case 'video':
        setPlaying(f)
        return
      case 'image':
        setViewing({ startId: f.id, items: shown })
        return
      case 'none':
        return
    }
  }

  function navigate(index: number) {
    setStack((prev) => (index < 0 ? [] : prev.slice(0, index + 1)))
    setQ('')
  }

  async function createFolder() {
    // Same guard shape as applyMove: merged view has no target account for a
    // new folder and the toolbar entry is disabled there — this backstop
    // keeps a stray invocation from writing to whatever the scope falls back to.
    if (merged) return
    const name = await promptAction(t('files.folder_name_prompt'))
    if (!name?.trim()) return
    setBusy(true)
    try {
      await apiPost(withAccount('folders', accountId), { parent_id: folderId, name: name.trim() })
      dropPrefix('files:')
      await fetchPage('', true)
    } catch (e) {
      if (!(e instanceof ApiError)) notifyError((e as Error).message)
    } finally {
      setBusy(false)
    }
  }

  async function rename(f: FileItem) {
    const name = await promptAction(t('files.rename_prompt'), f.name)
    if (!name?.trim() || name.trim() === f.name) return
    setBusy(true)
    try {
      // The row's own account: merged listings stamp it, single-account rows
      // fall back to the scope, which is the page's account there.
      await apiPatch(withAccount(`files/${f.id}`, f.account_id || scope), { name: name.trim() })
      dropPrefix('files:')
      await fetchPage('', true)
    } catch (e) {
      if (!(e instanceof ApiError)) notifyError((e as Error).message)
    } finally {
      setBusy(false)
    }
  }

  async function remove(ids: string[], mode: DeleteMode) {
    if (!ids.length) return
    setRemoveAsk(null)
    setBusy(true)
    try {
      const plan = deletePlan(mode, lang)
      // A merged selection spans accounts: split the rows by the account that
      // served each one and send that account its own delete request; rows
      // without a stamp land under the scope itself (single-account view),
      // which is one request exactly like before.
      const wanted = new Set(ids)
      const groups = groupByAccount(
        items.filter((f) => wanted.has(f.id)),
        scope,
      )
      let pending = false
      for (const [acct, acctIds] of groups) {
        const res = await apiPost<{ pending: boolean }>(withAccount(plan.path, acct), { ids: acctIds })
        if (res.pending) pending = true
      }
      notify(pending ? t('common.submitted') : plan.notice, 'info')
      clearSelection()
      dropPrefix('files:')
      await fetchPage('', true)
    } catch (e) {
      if (!(e instanceof ApiError)) notifyError((e as Error).message)
    } finally {
      setBusy(false)
    }
  }

  async function applyMove(destId: string) {
    if (!move) return
    // The move modal has no entry point in merged view (see the disabled
    // menu entries); this guard keeps a stray open from writing anywhere.
    if (merged) return
    setBusy(true)
    try {
      const res = await apiPost<{ pending: boolean }>(withAccount(`files/${move.mode}`, accountId), {
        ids: move.ids,
        to_parent_id: destId,
      })
      notify(res.pending ? t('common.submitted') : move.mode === 'move' ? t('files.moved') : t('files.copied'), 'info')
      setMove(null)
      clearSelection()
      dropPrefix('files:')
      await fetchPage('', true)
    } catch (e) {
      if (!(e instanceof ApiError)) notifyError((e as Error).message)
    } finally {
      setBusy(false)
    }
  }

  // 人工标记已下载 / 未下载 acts only on rows the relation table connects to a
  // share; a plain drive file has no share identity to record.
  async function markFiles(rows: FileItem[]) {
    const candidates = rows.filter((f) => !isFolder(f) && f.share_origin)
    if (candidates.length === 0) return
    const downloaded = !candidates.every((f) => f.downloaded)
    setBusy(true)
    try {
      notify(
        await markDownloads(
          candidates.map((f) => ({ copy_file_id: f.id })),
          downloaded,
          lang,
        ),
        'info',
      )
      setMenu(null)
      clearSelection()
      dropPrefix('files:')
      await fetchPage('', true)
    } catch (err) {
      if (!(err instanceof ApiError)) notifyError((err as Error).message)
    } finally {
      setBusy(false)
    }
  }

  async function download(ids: string[]) {
    const fileIDs = ids.filter((id) => {
      const f = items.find((item) => item.id === id)
      return f && !isFolder(f)
    })
    if (!fileIDs.length) {
      notifyError(t('files.folder_download_unsupported'))
      return
    }
    setBusy(true)
    try {
      // No directory in the request: downloads go to the folder configured in
      // settings, which the server validates against the user's grants. Every
      // item names the account that served its row — merged rows carry the
      // stamp, single-account rows fall back to the scope — so the queue acts
      // on the same drives the listing came from.
      const rowOf = new Map(items.map((f) => [f.id, f]))
      notify(
        await queueDownloads(
          fileIDs.map((file_id) => ({ file_id, account_id: rowOf.get(file_id)?.account_id || scope })),
          lang,
        ),
        'info',
      )
      clearSelection()
    } catch (e) {
      if (!(e instanceof ApiError)) notifyError(downloadErrorMessage(e, lang))
    } finally {
      setBusy(false)
    }
  }

  async function queueUploads(paths: string[]) {
    if (!paths.length) return
    setBusy(true)
    try {
      const res = await apiPost<{ created: unknown[] }>(withAccount('uploads', accountId), {
        local_paths: paths,
        parent_id: folderId,
      })
      notify(t('files.queued_uploads').replace('{n}', String(res.created.length)), 'info')
    } catch (e) {
      if (!(e instanceof ApiError)) notifyError((e as Error).message)
    } finally {
      setBusy(false)
    }
  }

  async function uploadFiles() {
    // Same guard shape as applyMove: the toolbar entry is disabled in merged
    // view — this backstop keeps a stray invocation from uploading to a
    // guessed account.
    if (merged) return
    if (pickerMode(hostAvailable()) === 'server') {
      setUploadPickerOpen(true)
      return
    }
    let paths: string[] = []
    if (hostAvailable()) {
      paths = await pickFiles(t('files.pick_upload_files'))
    } else {
      const asked = askPath(t('files.ask_upload_file'))
      if (asked) paths = [asked]
    }
    await queueUploads(paths)
  }

  function handleDrop(destId: string | null) {
    // Merged view is read-only for moves: rows cannot start a drag and drops
    // cannot land, so a drop here is a no-op (the rows' parent ids are
    // per-account and mean nothing shared anyway).
    if (merged) {
      dragged.current = null
      return
    }
    const f = dragged.current
    dragged.current = null
    if (!f) return
    if (destId === f.id) {
      notifyError(t('files.move_into_self'))
      return
    }
    const ids = selected.has(f.id) ? [...selected] : [f.id]
    // Dropping applies immediately; the dialog is only for the menu path.
    void (async () => {
      setBusy(true)
      try {
        const res = await apiPost<{ pending: boolean }>(withAccount('files/move', accountId), {
          ids,
          to_parent_id: destId ?? '',
        })
        notify(res.pending ? t('common.submitted') : t('files.moved'), 'info')
        setMove(null)
        clearSelection()
        dropPrefix('files:')
      await fetchPage('', true)
      } catch (e) {
        if (!(e instanceof ApiError)) notifyError((e as Error).message)
      } finally {
        setBusy(false)
      }
    })()
  }

  function goUp() {
    if (stack.length === 0) return
    navigate(stack.length - 2)
  }

  // 更多 opens the same context menu at the button, with the actions that act
  // on the current selection.
  function openMore(e: MouseEvent<HTMLButtonElement>) {
    // The window listener that closes the menu is registered right after this
    // state update commits; without stopping propagation this same click
    // would reach it and close the menu immediately.
    e.stopPropagation()
    const r = e.currentTarget.getBoundingClientRect()
    setMenu({ x: r.left, y: r.bottom + 4, file: null })
  }

  const markRows = shown.filter((f) => selectedIds.includes(f.id) && !isFolder(f) && f.share_origin)

  return (
    <section className="file-page">
      <div className="fm-nav">
        <div className="crumb-box">
          <Breadcrumb stack={stack} onNavigate={navigate} onDropOn={handleDrop} />
        </div>
        <button className="icon-btn" type="button" onClick={goUp} disabled={stack.length === 0} title={t('share.up_title')} aria-label={t('share.up_title')}>
          <UpIcon />
        </button>
        <button
          className="icon-btn"
          type="button"
          onClick={() => void fetchPage('', true)}
          disabled={loading}
          title={t('common.refresh')}
          aria-label={t('common.refresh')}
        >
          <RefreshIcon />
        </button>
        {/* Empty span between refresh and the filter box; on macOS desktop it
            is the draggable title-bar gap beside the sidebar brand. */}
        <span className="titlebar-drag-gap" aria-hidden="true" />
        {/* A <form> of its own: a bare input joins Chrome's implicit "unowned"
            form, where the kept-alive Settings password field makes Chrome
            offer saved logins. See Favorites.tsx. */}
        <form className="fm-search" role="search" onSubmit={(e) => e.preventDefault()}>
          <SearchIcon />
          <input
            type="search"
            name="files-filter"
            autoComplete="off"
            placeholder={t('share.filter_placeholder')}
            aria-label={t('share.filter_placeholder')}
            value={q}
            onChange={(e) => setQ(e.target.value)}
          />
        </form>
        <AccountSwitcher accounts={accounts} scope={scope} onChange={setCurrent} />
      </div>

      <div className="fm-actions">
        <button
          className="btn-icon primary"
          type="button"
          onClick={() => void uploadFiles()}
          disabled={merged || busy}
          title={merged ? t('files.merged_readonly') : undefined}
        >
          <UploadIcon />
          {t('files.upload')}
        </button>
        <button
          className="btn-icon"
          type="button"
          onClick={createFolder}
          disabled={merged || busy}
          title={merged ? t('files.merged_readonly') : undefined}
        >
          <FolderPlusIcon />
          {t('files.new_folder')}
        </button>
        <button
          className="btn-icon compact-action"
          aria-label={t('common.download')}
          type="button"
          onClick={() => void download(selectedIds)}
          disabled={busy || selectedIds.length === 0}
        >
          <DownloadIcon />
          <span>{t('common.download')}</span>
        </button>
        <button
          className="btn-icon compact-action"
          aria-label={t('common.delete')}
          type="button"
          onClick={() => setRemoveAsk(selectedIds)}
          disabled={busy || selectedIds.length === 0}
        >
          <TrashIcon />
          <span>{t('common.delete')}</span>
        </button>
        <button className="btn-icon more-action" type="button" onClick={openMore}>
          <MoreIcon />
          {t('files.more')}
        </button>

        <span className="fm-spacer" />

        <label className="fm-pick">
          <select value={kind} onChange={(e) => setKind(e.target.value as KindFilter)} aria-label={t('files.filter_label')}>
            <option value="all">{t('files.kind_all')}</option>
            <option value="folder">{t('files.kind_folder')}</option>
            <option value="file">{t('files.kind_file')}</option>
          </select>
        </label>
        <label className="fm-pick">
          <SortIcon />
          <select
            value={`${sortKey}:${sortDir}`}
            onChange={(e) => {
              const [k, d] = e.target.value.split(':')
              setSortKey(k as SortKey)
              setSortDir(d as SortDir)
            }}
            aria-label={t('favorites.sort_label')}
          >
            <option value="name:asc">{t('share.sort_name')} ↑</option>
            <option value="name:desc">{t('share.sort_name')} ↓</option>
            <option value="modified:desc">{t('share.sort_time')} ↓</option>
            <option value="modified:asc">{t('share.sort_time')} ↑</option>
            <option value="size:desc">{t('files.th_size')} ↓</option>
            <option value="size:asc">{t('files.th_size')} ↑</option>
          </select>
        </label>
        <div className="segmented" role="group" aria-label={t('vfav.view_label')}>
          <button
            type="button"
            className={view === 'list' ? 'active' : ''}
            onClick={() => setView('list')}
            title={t('vfav.view_list')}
            aria-label={t('vfav.view_list')}
          >
            <ListIcon />
          </button>
          <button
            type="button"
            className={view === 'grid' ? 'active' : ''}
            onClick={() => setView('grid')}
            title={t('vfav.view_grid')}
            aria-label={t('vfav.view_grid')}
          >
            <GridIcon />
          </button>
        </div>
      </div>

      {/* One line per account whose page of a merged listing failed: its rows
          are simply missing, so the failure has to say itself. */}
      {accountErrors.length > 0 && (
        <p className="muted small">
          {t('files.account_errors')}
          {accountErrors
            .map((e) =>
              t('common.account_error_line')
                .replace('{name}', accountLabel(byId, e.account_id, e.account_name, lang))
                .replace('{error}', e.error),
            )
            .join(lang === 'en' ? '; ' : '；')}
        </p>
      )}

      {!loading && shown.length === 0 && (
        <div className="empty-state">
          {items.length === 0 ? <FolderIcon size={32} /> : <SearchIcon size={32} />}
          <p>{items.length === 0 ? t('files.empty_folder') : t('files.no_match')}</p>
        </div>
      )}

      <div className="file-body" ref={bodyRef} onMouseDown={startMarquee}>
        {view === 'list' ? (
          <FileTable
            items={shown}
            selected={selected}
            onSelect={select}
            onOpen={openFile}
            onMenu={(e, f) => {
              e.preventDefault()
              setMenu({ x: e.clientX, y: e.clientY, file: f })
            }}
            // No drag source in merged view: rows carry no cross-account
            // parent, so FileTable drops its draggable attribute entirely.
            onDragStart={
              merged
                ? undefined
                : (f) => {
                    dragged.current = f
                  }
            }
            onDropOn={(id) => handleDrop(id)}
            badge={(f) =>
              f.downloaded
                ? { icon: <DownloadedIcon size={13} />, title: t('share.badge_downloaded'), kind: 'downloaded' as const }
                : null
            }
            accountOf={accountSuffix}
            thumbSrc={(f) => `${basePath}/api/${thumbPath(f.id, undefined, f.account_id || accountId)}`}
            hoverInfo={(f) => ({ account: accountLabel(byId, f.account_id || accountId, f.account_name, lang) })}
          />
        ) : (
          <FileGrid
            accountOf={accountSuffix}
            thumbSrc={(f) => `${basePath}/api/${thumbPath(f.id, undefined, f.account_id || accountId)}`}
            items={shown}
            selected={selected}
            onSelect={select}
            onOpen={openFile}
            onMenu={(e, f) => {
              e.preventDefault()
              setMenu({ x: e.clientX, y: e.clientY, file: f })
            }}
            // Same as the table: merged tiles are not draggable.
            onDragStart={
              merged
                ? undefined
                : (f) => {
                    dragged.current = f
                  }
            }
            onDropOn={(id) => handleDrop(id)}
            badge={(f) =>
              f.downloaded
                ? { icon: <DownloadedIcon size={13} />, title: t('share.badge_downloaded'), kind: 'downloaded' as const }
                : null
            }
            hoverInfo={(f) => ({ account: accountLabel(byId, f.account_id || accountId, f.account_name, lang) })}
          />
        )}
        {marqueeRect && (
          <div
            className="marquee"
            style={{ left: marqueeRect.left, top: marqueeRect.top, width: marqueeRect.width, height: marqueeRect.height }}
          />
        )}
        {/* Inside the scroll area: the observer sees it only when the list
            really reached its end. */}
        <div ref={sentinel} className="sentinel" />
        {loading && <p className="muted">{t('common.loading')}</p>}
      </div>

      <StatusBar selected={selectedIds.length} total={shown.length} />

      {menu && (
        <div className="context-menu" style={{ left: menu.x, top: menu.y }}>
          {menu.file ? (
            <>
              {isFolder(menu.file) && (
                <button
                  type="button"
                  onClick={() => {
                    openFile(menu.file!)
                    setMenu(null)
                  }}
                >
                  {t('files.open')}
                </button>
              )}
              {/* A stamp-less row in merged view is a folded multi-account
                  folder: no single target account, so rename/delete are
                  disabled here — the row's own `f.account_id || scope`
                  fallback would wrongly send them to the 'all' scope. */}
              <button
                type="button"
                disabled={merged && !menu.file.account_id}
                title={merged && !menu.file.account_id ? t('files.merged_readonly') : undefined}
                onClick={() => void rename(menu.file!)}
              >
                {t('account.rename')}
              </button>
              <button
                type="button"
                disabled={merged}
                onClick={() => {
                  if (merged) return
                  setMove({ mode: 'move', ids: [menu.file!.id] })
                }}
              >
                {t('files.move_to')}
              </button>
              <button
                type="button"
                disabled={merged}
                onClick={() => {
                  if (merged) return
                  setMove({ mode: 'copy', ids: [menu.file!.id] })
                }}
              >
                {t('files.copy_to')}
              </button>
              {isImage(menu.file) && (
                <button
                  type="button"
                  onClick={() => {
                    openFile(menu.file!)
                    setMenu(null)
                  }}
                >
                  {t('files.preview')}
                </button>
              )}
              {isVideo(menu.file) && (
                <button
                  type="button"
                  onClick={() => {
                    openFile(menu.file!)
                    setMenu(null)
                  }}
                >
                  {t('files.play')}
                </button>
              )}
              {!isFolder(menu.file) && (
                <button type="button" onClick={() => void download([menu.file!.id])}>
                  {t('common.download')}
                </button>
              )}
              {!isFolder(menu.file) && menu.file.share_origin && (
                <button type="button" onClick={() => void markFiles([menu.file!])}>
                  {markActionLabel([menu.file!], lang)}
                </button>
              )}
              <button
                type="button"
                className="danger"
                disabled={merged && !menu.file.account_id}
                title={merged && !menu.file.account_id ? t('files.merged_readonly') : undefined}
                onClick={() => void remove([menu.file!.id], 'trash')}
              >
                {t('files.trash_it')}
              </button>
            </>
          ) : (
            <>
              <button
                type="button"
                disabled={merged || selectedIds.length === 0}
                onClick={() => {
                  if (merged) return
                  setMenu(null)
                  setMove({ mode: 'move', ids: selectedIds })
                }}
              >
                {t('files.move_to')}
              </button>
              <button
                type="button"
                disabled={merged || selectedIds.length === 0}
                onClick={() => {
                  if (merged) return
                  setMenu(null)
                  setMove({ mode: 'copy', ids: selectedIds })
                }}
              >
                {t('files.copy_to')}
              </button>
              {markRows.length > 0 && (
                <button type="button" disabled={merged} onClick={() => void markFiles(markRows)}>
                  {markActionLabel(markRows, lang)}
                </button>
              )}
              <button type="button" onClick={() => selectAll()}>
                {t('files.select_all')}
              </button>
              <button type="button" onClick={() => clearSelection()}>
                {t('files.clear_selection')}
              </button>
            </>
          )}
        </div>
      )}

      {playing && (
        <DrivePlayer
          fileId={playing.id}
          name={playing.name}
          account={playing.account_id || accountId}
          onClose={() => setPlaying(null)}
        />
      )}

      {uploadPickerOpen && (
        <ServerBrowser
          mode="files"
          title={t('files.pick_upload_files')}
          onClose={() => setUploadPickerOpen(false)}
          onPick={(paths) => {
            setUploadPickerOpen(false)
            void queueUploads(paths)
          }}
        />
      )}

      {viewing && (
        <ImageViewer
          items={viewing.items}
          startId={viewing.startId}
          accountOf={(f) => f.account_id || accountId}
          onClose={() => setViewing(null)}
        />
      )}

      {move && (
        <div className="modal-backdrop" onClick={() => setMove(null)}>
          <div className="modal" onClick={(e) => e.stopPropagation()}>
            <h3>{move.mode === 'move' ? t('files.move_to') : t('files.copy_to')}</h3>
            <div className="dest-list">
              <button type="button" onClick={() => void applyMove('')} disabled={busy}>
                {t('files.root_dest')}
              </button>
              {stack
                .filter((c) => !move.ids.includes(c.id))
                .map((c) => (
                  <button key={c.id} type="button" onClick={() => void applyMove(c.id)} disabled={busy}>
                    {c.name}
                  </button>
                ))}
            </div>
            <p className="muted small">{t('files.move_hint').replace('{n}', String(move.ids.length))}</p>
            <button type="button" onClick={() => setMove(null)}>
              {t('common.cancel')}
            </button>
          </div>
        </div>
      )}

      {removeAsk && (
        <div className="modal-backdrop" onClick={() => setRemoveAsk(null)}>
          <div
            className="modal"
            role="dialog"
            aria-modal="true"
            aria-label={t('common.delete')}
            onClick={(e) => e.stopPropagation()}
          >
            <h3><TrashIcon size={20} /> {t('files.remove_ask').replace('{n}', String(removeAsk.length))}</h3>
            <p className="muted small">{t('files.remove_hint')}</p>
            <div className="actions remove-actions">
              <button type="button" className="danger" disabled={busy} onClick={() => void remove(removeAsk, 'delete')}>
                {t('trash.delete_forever')}
              </button>
              <button type="button" autoFocus onClick={() => setRemoveAsk(null)}>
                {t('common.cancel')}
              </button>
              <button type="button" className="primary" disabled={busy} onClick={() => void remove(removeAsk, 'trash')}>
                {t('files.trash_it')}
              </button>
            </div>
          </div>
        </div>
      )}
    </section>
  )
}
