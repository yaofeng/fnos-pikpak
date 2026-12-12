import { useCallback, useEffect, useRef, useState } from 'react'
import { apiDelete, apiGet, apiGetQuiet, apiPost, basePath, ApiError } from '../api'
import { accountLabel } from '../accounts'
import { useAccounts } from '../AccountContext'
import { downloadErrorMessage, markActionLabel, markDownloads, queueDownloads, type DownloadItem } from '../downloads'
import { reopenKey, shouldSkipReopen } from '../reopen'
import { iinaURL } from '../iina'
import { waitForVideoJob } from '../videoPrepare'
import { filterFiles, isFolder, isVideo, openAction, previewMode, sortFiles, thumbPath, type FileItem, type SortDir, type SortKey } from '../files'
import { openInitialPath, relativePathLabel, searchResultNote, searchShowsOnlyDescendants, stackFromInitialPath, type PathNode, type ShareSearchHit, type ShareSearchPayload } from '../shareSearch'
import { appendSharePage, onlyFolderEntry, shareBadgeKind, type ShareDirPage } from '../shares'
import { cacheShareIndexing, type CacheStatus } from '../settings'
import {
  shareCacheNotice,
  shareRefreshPollIntervalMS,
  shareRefreshStep,
  startShareRefresh,
  type ShareCacheState,
  type ShareRefreshPlan,
} from '../shareStale'
import { dateText } from '../dates'
import { getLang, makeT } from '../i18n'
import { notify, notifyError } from '../toast'
import { useFileSelection } from '../useFileSelection'
import FileGrid from './FileGrid'
import FileTable from './FileTable'
import ImageViewer from './ImageViewer'
import Player from './Player'
import StatusBar from './StatusBar'
import {
  CheckIcon,
  DownloadIcon,
  DownloadedIcon,
  GridIcon,
  HomeIcon,
  ListIcon,
  PlayIcon,
  RefreshIcon,
  RestoreIcon,
  SearchIcon,
  StarIcon,
  SortIcon,
} from './icons'

// The share browser mirrors 我的文件 inside a share: the same navigation and
// action toolbars, the same selection, list/icon views and sort. Folders open
// in place, files play or download through a signed URL, and anything can be
// restored into the user's own drive. The pass code is typed here, sent to the
// server once, and never comes back.
type ShareInfo = ShareDirPage & {
  share_id: string
  title: string
  owner?: string
  protected: boolean
}

type SharePage = ShareDirPage

type ShareFileUrls = {
  file_id: string
  name: string
  mime: string
  size: number
  stream_url: string
  download_url: string
  // Set only when 播放器 = IINA: the share's own CDN link for the external
  // player.
  direct_url?: string
}

type Crumb = { id: string; name: string }

export type ShareState = { title: string; passCode: string; protected: boolean; owner: string }

// shareBadge marks the videos the app already knows. 已下载 wins over 已收藏
// and 已转存: only one badge is drawn, see shareBadgeKind.
function shareBadge(f: FileItem, t: (key: string) => string) {
  switch (shareBadgeKind(Boolean(f.downloaded), Boolean(f.favorited), Boolean(f.restored))) {
    case 'downloaded':
      return { icon: <DownloadedIcon size={13} />, title: t('share.badge_downloaded'), kind: 'downloaded' as const }
    case 'star':
      return { icon: <StarIcon size={13} filled />, title: t('share.badge_star'), kind: 'star' as const }
    case 'restored':
      return { icon: <CheckIcon size={13} />, title: t('vfav.restored_badge'), kind: 'restored' as const }
    default:
      return null
  }
}

export default function ShareBrowser({
  url,
  favoriteId,
  initialTitle,
  initialPassCode,
  onState,
  onTitle,
  onHome,
  initialPath,
}: {
  url?: string
  favoriteId?: number
  initialTitle?: string
  // initialPassCode reopens a share whose tab was switched away: the code was
  // already typed and accepted, so asking for it again would be churn.
  initialPassCode?: string
  // initialPath opens the share straight onto a folder (the ancestor path
  // within the share); it is consumed by the first successful open only.
  initialPath?: PathNode[]
  onState?: (state: ShareState) => void
  onTitle?: (title: string) => void
  // onHome adds a home button that leaves the share for its host page, the
  // favourites home. Search tabs have no such home, so they omit it.
  onHome?: () => void
}) {
  const lang = getLang()
  const t = makeT(lang)
  const { byId } = useAccounts()
  const [shareId, setShareId] = useState('')
  const [title, setTitle] = useState(initialTitle ?? t('share.fallback_title'))
  const [owner, setOwner] = useState('')
  const [passCode, setPassCode] = useState('')
  const [needPass, setNeedPass] = useState(false)
  const [opening, setOpening] = useState(false)

  const [items, setItems] = useState<FileItem[] | null>(null)
  // pageToken walks the current directory's cached snapshot; total is the
  // server's row count for that snapshot. An empty token means the end.
  const [pageToken, setPageToken] = useState('')
  const [total, setTotal] = useState(0)
  const [loadingMore, setLoadingMore] = useState(false)
  const [stack, setStack] = useState<Crumb[]>([])
  // rootSkipped says the share's root held one folder and was stepped through;
  // going "up" from that folder would only show a level with no choice.
  const [rootSkipped, setRootSkipped] = useState(false)
  const [loading, setLoading] = useState(false)
  const [busy, setBusy] = useState('')
  const [playing, setPlaying] = useState<FileItem | null>(null)
  // viewing holds the image the overlay is open on. The overlay cycles through
  // the rows currently displayed, so search preview stays within its hits.
  const [viewing, setViewing] = useState<string | null>(null)
  // directPlay carries a prepared copy's signed URL straight into the player.
  const [directPlay, setDirectPlay] = useState<{ file_id: string; name: string; stream_url: string } | null>(null)
  // The star in the address bar toggles this share's 分享收藏, like the star
  // in a browser: filled when saved, click again to remove.
  const [favoriteID, setFavoriteID] = useState(favoriteId ?? 0)

  // The toolbars follow 我的文件: a local filter, a sort key, and the view.
  // q is now a server-side subtree search; hits holds its rows and null means
  // no search is showing (or the debounced request has not answered yet).
  const [q, setQ] = useState('')
  const [hits, setHits] = useState<ShareSearchHit[] | null>(null)
  // searchMeta carries the server's total/local_total/truncated for the page
  // on screen: the table says when rows were left out, and whether the matches
  // are only in subfolders. total_at_least marks a 500+ short-word result.
  const [searchMeta, setSearchMeta] = useState<{
    total: number
    truncated: boolean
    total_at_least?: boolean
    local_total?: number
  } | null>(null)
  // dirTruncated says the last folder listing hit the server's row cap.
  const [dirTruncated, setDirTruncated] = useState(false)
  // dirCache is the freshness/failure state of the directory on screen. It
  // drives the "stale / refresh failed / last updated" note and decides
  // whether a bounded silent refresh is worth starting.
  const [dirCache, setDirCache] = useState<ShareCacheState>({})
  // refreshInFlight is true while the bounded silent refresh is running. It
  // keeps the "updating in the background" hint visible even before the next
  // response reports the server-side task.
  const [refreshInFlight, setRefreshInFlight] = useState(false)
  // indexIncomplete says this share is still crawling or was never fully
  // indexed, so a search may be missing rows.
  const [indexIncomplete, setIndexIncomplete] = useState(false)
  // searchFailed separates a failed request from a real "no matches": the
  // toast carries the error, the table says the search could not run.
  const [searchFailed, setSearchFailed] = useState(false)
  const [sortKey, setSortKey] = useState<SortKey>('name')
  const [sortDir, setSortDir] = useState<SortDir>('asc')
  const [view, setView] = useState<'list' | 'grid'>('grid')

  // Callbacks belong to the parent; a ref keeps them out of the open effect's
  // dependency list, so a re-render never reopens the share.
  const callbacks = useRef({ onState, onTitle })
  callbacks.current = { onState, onTitle }
  // The parent may retitle the tab once the share reports its own name; that
  // must not reopen the share, so the fallback title lives in a ref too.
  const fallbackTitle = useRef(initialTitle)
  fallbackTitle.current = initialTitle
  const rememberedCode = useRef(initialPassCode ?? '')
  rememberedCode.current = initialPassCode ?? rememberedCode.current

  // initialPath is a one-shot entry point: the first successful open consumes
  // it, so a later refresh or pass-code open starts from the share's own root.
  const initialPathApplied = useRef(false)
  // searchSeq orphans stale search answers: only the latest query may paint.
  const searchSeq = useRef(0)
  // reqId orphans listing requests a newer view superseded: their late
  // responses must never paint over the rows a newer view already chose.
  const reqId = useRef(0)
  // viewRef names the directory the screen is showing; the silent refresh may
  // only paint a response that still belongs to it.
  const viewRef = useRef({ shareId: '', folderId: '' })
  // loadedMoreRef says the walk left page one: replacing the rows with a fresh
  // first page would throw away what the person already loaded.
  const loadedMoreRef = useRef(false)
  const pollCancelRef = useRef<(() => void) | null>(null)

  // The index status is a quiet read, not a poll: the browser only needs to
  // know whether a share's index is still filling when it opens or searches.
  const fetchIndexStatus = useCallback(async (sid: string) => {
    if (!sid) return
    try {
      const status = await apiGetQuiet<CacheStatus>('share-cache/status')
      setIndexIncomplete(cacheShareIndexing(status, sid))
    } catch {
      // Search still works without the hint.
    }
  }, [])

  const open = useCallback(
    async (code: string, opts?: { force?: boolean }) => {
      // Orphan any listing request a previous view left in flight, so its
      // response cannot land after the refetch and paint subfolder rows over
      // the fresh root.
      reqId.current++
      stopSilentRefresh()
      setOpening(true)
      try {
        const base = favoriteId
          ? `share?favorite_id=${favoriteId}`
          : `share?url=${encodeURIComponent(url ?? '')}`
        const suffix = !favoriteId && code ? `&pass_code=${encodeURIComponent(code)}` : ''
        const force = opts?.force ? '&refresh=1' : ''
        // Opening a protected share answers pass_code_required first: that is
        // the form, not a failure to shout about.
        const info = await apiGetQuiet<ShareInfo>(base + suffix + force)
        const name = info.title || fallbackTitle.current || t('share.fallback_title')
        const rootItems = info.items ?? []
        const rootToken = info.next_page_token ?? ''
        const rootTotal = info.total ?? rootItems.length
        // A root that is a single folder is stepped through: the browser
        // opens that folder and offers no way back to the level above it.
        const skip = onlyFolderEntry(rootItems, rootToken, rootTotal)
        const skipNode = skip ? { id: skip.id, name: skip.name } : null
        // initialPath is consumed by this first successful open: a later
        // refresh of the same mounted share starts where the share root says.
        const firstOpen = !initialPathApplied.current
        initialPathApplied.current = true
        const initial = firstOpen ? stackFromInitialPath(initialPath ?? [], skipNode) : []
        const entry = initial.length ? initial : skipNode ? [skipNode] : []
        setShareId(info.share_id)
        void fetchIndexStatus(info.share_id)
        setTitle(name)
        setOwner(info.owner ?? '')
        setItems(entry.length ? null : rootItems)
        setPageToken(entry.length ? '' : rootToken)
        setTotal(entry.length ? 0 : rootTotal)
        setDirTruncated(!entry.length && info.truncated === true && !rootToken)
        setLoadingMore(false)
        setStack(entry)
        setRootSkipped(Boolean(skipNode && entry.length > 0 && entry[0].id === skipNode.id))
        setQ('')
        setHits(null)
        setSearchMeta(null)
        loadedMoreRef.current = false
        viewRef.current = {
          shareId: info.share_id,
          folderId: entry.length ? entry[entry.length - 1].id : '',
        }
        applyDirCache(info)
        if (!entry.length) scheduleSilentRefresh(info, info.share_id, '')
        if (entry.length) void loadFolder(entry[entry.length - 1].id, info.share_id, { force: opts?.force })
        setNeedPass(false)
        setPassCode(code)
        callbacks.current.onState?.({ title: name, passCode: code, protected: info.protected, owner: info.owner ?? '' })
        callbacks.current.onTitle?.(name)
      } catch (err) {
        const code2 = err instanceof ApiError ? err.code : ''
        // A protected share's first open always answers pass_code_required:
        // that is the form, not a failure to shout about. A wrong code reopens
        // the form too, but the reason itself is spoken by a toast (the quiet
        // read does not raise one), as is any other open failure.
        if (code2 === 'pass_code_required' || code2 === 'pass_code_wrong') {
          if (code2 === 'pass_code_wrong') notifyError((err as Error).message)
          setNeedPass(true)
        } else {
          notifyError((err as Error).message)
        }
        setItems(null)
      } finally {
        setOpening(false)
      }
    },
    [url, favoriteId, initialPath, fetchIndexStatus],
  )

  // An Activity re-show reruns this effect with the share unchanged: the key
  // remembers the open this instance already did, and only a first run (or a
  // remount, which resets the ref) goes through. Direct open() calls — the
  // pass form and the refresh button — bypass the guard entirely; url and
  // favoriteId never change for a mounted instance, so the key is stable.
  const openedKey = useRef<string | null>(null)
  useEffect(() => {
    const key = reopenKey([url, favoriteId])
    if (shouldSkipReopen(openedKey.current, key)) return
    openedKey.current = key
    setPassCode(rememberedCode.current)
    void open(rememberedCode.current)
  }, [open, url, favoriteId])

  // A poll must not outlive the mounted browser.
  useEffect(() => () => stopSilentRefresh(), [])

  // stopSilentRefresh cancels the pending check when the view changes or the
  // browser unmounts.
  function stopSilentRefresh() {
    pollCancelRef.current?.()
    pollCancelRef.current = null
    setRefreshInFlight(false)
  }

  function applyDirCache(page: ShareDirPage) {
    setDirCache({
      stale: page.stale === true,
      fetched_at: page.fetched_at ?? '',
      error_kind: page.error_kind ?? '',
      generation: page.generation ?? 0,
      refreshing: page.refreshing === true,
    })
  }

  // setDirRows paints a fresh snapshot over the rows on screen without a
  // loading state: the silent refresh must not flash or clear a search.
  function setDirRows(page: ShareDirPage) {
    const rows = page.items ?? []
    setItems(rows)
    setPageToken(page.next_page_token ?? '')
    setTotal(page.total ?? rows.length)
    setDirTruncated(page.truncated === true && !(page.next_page_token ?? ''))
  }

  // scheduleSilentRefresh follows a stale directory while the server says its
  // background task is in flight: at most three checks in sixty seconds, then
  // it stops. A new generation (or a calibration that found no change)
  // repaints the rows once; a failed or backed-off task stops the poll and
  // leaves the notice in place.
  function scheduleSilentRefresh(page: ShareDirPage, sid: string, folderId: string) {
    stopSilentRefresh()
    const initial = startShareRefresh(page, Date.now())
    if (!initial) return
    // A newer listing request (a manual refresh, another folder) invalidates
    // this poll: its snapshot may be older than what that request painted.
    const seq = reqId.current
    let plan: ShareRefreshPlan = initial
    let stopped = false
    let timer: ReturnType<typeof setTimeout> | undefined
    const cancel = () => {
      if (stopped) return
      stopped = true
      if (timer !== undefined) clearTimeout(timer)
      if (pollCancelRef.current === cancel) pollCancelRef.current = null
      setRefreshInFlight(false)
    }
    pollCancelRef.current = cancel
    setRefreshInFlight(true)
    const tick = () => {
      timer = setTimeout(async () => {
        if (stopped) return
        let next: SharePage
        try {
          next = await apiGetQuiet<SharePage>(
            `share/files?share_id=${encodeURIComponent(sid)}&parent_id=${encodeURIComponent(folderId)}`,
          )
        } catch {
          // A quiet poll that fails is not worth a toast; stopping early is
          // inside the budget.
          cancel()
          return
        }
        if (stopped) return
        const step = shareRefreshStep(plan, next, Date.now())
        plan = step.plan
        if (seq !== reqId.current || viewRef.current.shareId !== sid || viewRef.current.folderId !== folderId) {
          cancel()
          return
        }
        applyDirCache(next)
        if (step.action === 'apply') {
          // Keep the pages already loaded: a refreshed first page would drop
          // them, and the next walk restarts from the new snapshot anyway.
          if (!loadedMoreRef.current) setDirRows(next)
          cancel()
          return
        }
        if (step.action === 'stop') {
          cancel()
          return
        }
        tick()
      }, shareRefreshPollIntervalMS)
    }
    tick()
  }

  async function loadFolder(parentId: string, sid = shareId, opts?: { force?: boolean }) {
    const id = ++reqId.current
    stopSilentRefresh()
    viewRef.current = { shareId: sid, folderId: parentId }
    loadedMoreRef.current = false
    setLoading(true)
    setLoadingMore(false)
    try {
      const refresh = opts?.force ? '&refresh=1' : ''
      const page = await apiGet<SharePage>(
        `share/files?share_id=${encodeURIComponent(sid)}&parent_id=${encodeURIComponent(parentId)}${refresh}`,
      )
      if (id !== reqId.current) return
      const rows = page.items ?? []
      setItems(rows)
      setPageToken(page.next_page_token ?? '')
      setTotal(page.total ?? rows.length)
      // truncated alone also covers "the index is still filling"; with a
      // cursor the user can load the rest, so only the no-cursor case is a
      // notice for the user.
      setDirTruncated(page.truncated === true && !(page.next_page_token ?? ''))
      setQ('')
      setHits(null)
      setSearchMeta(null)
      applyDirCache(page)
      scheduleSilentRefresh(page, sid, parentId)
    } catch (err) {
      if (id !== reqId.current) return
      if (err instanceof ApiError && err.code === 'share_session_missing') {
        // The server forgot the session (restart): reopen with the code that
        // already worked, straight to the API to rebuild it.
        void open(passCode, { force: true })
        return
      }
      if (!(err instanceof ApiError)) notifyError((err as Error).message)
    } finally {
      if (id === reqId.current) setLoading(false)
    }
  }

  // loadMore appends the directory's next page. The rows stay appended (a
  // re-render keeps the scroll position) and the button disappears when the
  // server reports no further cursor. Search mode has its own result list and
  // never pages this way.
  async function loadMore() {
    if (!pageToken || loadingMore || loading || searched) return
    const parentId = stack.length ? stack[stack.length - 1].id : ''
    const id = reqId.current
    setLoadingMore(true)
    try {
      const page = await apiGetQuiet<SharePage>(
        `share/files?share_id=${encodeURIComponent(shareId)}&parent_id=${encodeURIComponent(parentId)}&page_token=${encodeURIComponent(pageToken)}`,
      )
      if (id !== reqId.current) return
      setItems((prev) => appendSharePage(prev ?? [], page.items ?? []))
      setPageToken(page.next_page_token ?? '')
      setTotal((prev) => page.total ?? prev + (page.items?.length ?? 0))
      setDirTruncated(page.truncated === true && !(page.next_page_token ?? ''))
      loadedMoreRef.current = true
      applyDirCache(page)
    } catch (err) {
      if (id !== reqId.current) return
      if (err instanceof ApiError && err.code === 'share_cache_page_stale') {
        // The directory was refreshed while we were paging. Reloading page one
        // is the retry: appending rows from two snapshots would mix them.
        void loadFolder(parentId)
        return
      }
      if (err instanceof ApiError) notifyError(err.message, err.detail)
      else notifyError((err as Error).message)
    } finally {
      if (id === reqId.current) setLoadingMore(false)
    }
  }

  // In-share search asks the server's subtree index: names come from SQLite,
  // so a hit can live in any folder below the one on screen. The query is
  // debounced, and a sequence number keeps an older answer from painting over
  // a newer one.
  useEffect(() => {
    const needle = q.trim()
    if (!needle || !shareId) {
      searchSeq.current++
      setHits(null)
      setSearchMeta(null)
      setSearchFailed(false)
      return
    }
    const seq = ++searchSeq.current
    const folderId = stack.length ? stack[stack.length - 1].id : ''
    setHits(null)
    setSearchMeta(null)
    setSearchFailed(false)
    // A quiet status read when the search runs is enough to know whether this
    // share's index is still filling; no polling belongs here.
    void fetchIndexStatus(shareId)
    const timer = setTimeout(() => {
      void (async () => {
        try {
          const page = await apiGet<ShareSearchPayload>(
            `share-cache/search?share_id=${encodeURIComponent(shareId)}&folder_id=${encodeURIComponent(folderId)}&q=${encodeURIComponent(needle)}&limit=500`,
          )
          if (seq !== searchSeq.current) return
          setHits((page.items ?? []).map((h) => ({ ...h, id: h.file_id })))
          setSearchMeta({
            total: page.total ?? page.items?.length ?? 0,
            truncated: page.truncated === true,
            total_at_least: page.total_at_least === true,
            local_total: page.local_total,
          })
        } catch (err) {
          if (seq !== searchSeq.current) return
          setHits([])
          setSearchMeta(null)
          // "No matches" would be a lie: the request itself did not run. The
          // api layer already raised the toast with the reason.
          setSearchFailed(true)
          if (!(err instanceof ApiError)) notifyError((err as Error).message)
        }
      })()
    }, 300)
    return () => clearTimeout(timer)
  }, [q, shareId, stack, fetchIndexStatus])

  function enter(f: FileItem) {
    setStack((prev) => [...prev, { id: f.id, name: f.name }])
    void loadFolder(f.id)
  }

  function goTo(index: number) {
    // The stepped-through root is not reachable from below.
    if (rootSkipped && index < 0) return
    const next = index < 0 ? [] : stack.slice(0, index + 1)
    setStack(next)
    void loadFolder(next.length ? next[next.length - 1].id : '')
  }

  // A double click follows the row's type: a folder enters it, a video is
  // 完整播放 (restore a copy into Pack From Shared and play that), an image opens
  // the overlay, and anything else does nothing. 预览 stays the explicit toolbar
  // button.
  function openFile(f: FileItem) {
    const action = openAction(f)
    if (q.trim()) {
      // A directory hit lands where the folder lives. A file hit acts in place
      // — image overlay or full playback — with the search results still
      // underneath, so closing the overlay returns to them.
      if (action === 'folder') openSearchHit(f as ShareSearchHit)
      else if (action === 'image') setViewing(f.id)
      else if (action === 'video') void fullPlay(f)
      return
    }
    if (action === 'folder') enter(f)
    else if (action === 'video') void fullPlay(f)
    else if (action === 'image') void preview(f)
  }

  // openSearchHit lands the browser on a directory hit: the folder itself. A
  // file hit never comes here — it acts on the file while search stays below.
  function openSearchHit(hit: ShareSearchHit) {
    const next = openInitialPath(hit, true)
    // Invalidate any search answer still in flight, then leave search mode
    // before the folder load clears it too.
    searchSeq.current++
    setQ('')
    setHits(null)
    setStack(next)
    void loadFolder(hit.file_id)
  }

  // handToIINA opens the external player with the original link the server
  // supplied for 播放器 = IINA. Nothing is proxied through this app.
  function handToIINA(directURL: string) {
    window.location.href = iinaURL(directURL)
    notify(t('vfav.iina_hint'), 'info')
  }

  // preview plays the share's own stream: nothing is restored. An image opens
  // the overlay instead, which fetches its own signed URLs — images never go
  // to IINA. Anything else has no preview.
  async function preview(f: FileItem) {
    if (isFolder(f)) {
      enter(f)
      return
    }
    const mode = previewMode(f)
    if (mode === 'image') {
      setViewing(f.id)
      return
    }
    if (mode !== 'video') return
    try {
      const got = await apiGet<ShareFileUrls>(
        `share/file?share_id=${encodeURIComponent(shareId)}&file_id=${encodeURIComponent(f.id)}`,
      )
      if (got.direct_url) {
        handToIINA(got.direct_url)
        return
      }
      setPlaying(f)
    } catch (err) {
      // Force: a cached view must not stand in for the session the server
      // just lost — the reopen has to reach the API to rebuild it.
      if (err instanceof ApiError && err.code === 'share_session_missing') void open(passCode, { force: true })
      else if (!(err instanceof ApiError)) notifyError((err as Error).message)
    }
  }

  const searched = q.trim() !== ''
  // cacheNotice is the one line the page shows about its snapshot's age or its
  // last refresh failure. It stays absent while the cache is fresh.
  const cacheNotice = shareCacheNotice(dirCache)
  // A capped search page leaves matches out; the note says how many. And when
  // every hit came from a subfolder, "本层无匹配" is the missing context.
  const resultNote = searched && hits ? searchResultNote(searchMeta, hits.length) : null
  const onlyDescendants = searched ? searchShowsOnlyDescendants(searchMeta) : false
  // While a search is showing, its server hits are the rows (an empty list
  // until the debounced answer arrives); otherwise the loaded folder, filtered
  // locally as before.
  const shown = searched
    ? sortFiles(hits ?? [], sortKey, sortDir)
    : sortFiles(filterFiles(items ?? [], q, 'all'), sortKey, sortDir)
  const { ids, selected, select, clear: clearSelection } = useFileSelection(shown.map((f) => f.id))

  const picked = shown.filter((f) => selected.has(f.id))
  const pickedFiles = picked.filter((f) => !isFolder(f))

  async function restore(list: FileItem[]) {
    if (list.length === 0) return
    setBusy('restore')
    try {
      // The server rotates the restore across accounts; the response names
      // the account that took the copies. A per-account refusal travels in
      // the ApiError detail, which the Toaster renders by itself.
      const res = await apiPost<{ ok?: boolean; account_id?: string; account_name?: string }>(
        'share/restore',
        { share_id: shareId, file_ids: list.map((f) => f.id) },
      )
      const account = accountLabel(byId, res.account_id, res.account_name, lang)
      notify(
        list.length === 1
          ? t('share.restored_one').replace('{name}', list[0].name).replace('{account}', account)
          : t('share.restored_many').replace('{n}', String(list.length)).replace('{account}', account),
        'info',
      )
      clearSelection()
    } catch (err) {
      // Force: a cached view must not stand in for the session the server
      // just lost — the reopen has to reach the API to rebuild it.
      if (err instanceof ApiError && err.code === 'share_session_missing') void open(passCode, { force: true })
      else if (!(err instanceof ApiError)) notifyError((err as Error).message)
    } finally {
      setBusy('')
    }
  }

  // 完整播放 restores the video into Pack From Shared (making room by purging the
  // oldest files) and plays that copy, so playback does not depend on the
  // share staying available.
  async function fullPlay(f: FileItem) {
    // Only a video full-plays: an image has its overlay, everything else has
    // neither action.
    if (previewMode(f) !== 'video') return
    setBusy('prepare')
    notify(t('vfav.restoring'), 'info')
    try {
      const started = await apiPost<{ job_id: string }>('videos/prepare', {
        share_id: shareId,
        file_id: f.id,
      })
      const job = await waitForVideoJob(started.job_id, {
        get: (id) => apiGet(`videos/jobs/${encodeURIComponent(id)}`),
      })
      if (!job.stream_url) throw new Error(t('vfav.prepare_no_stream'))
      // The copy now sits in Pack From Shared, so the tile earns its check
      // without another listing — in the folder rows and in search results.
      setItems((prev) => (prev ?? []).map((item) => (item.id === f.id ? { ...item, restored: true } : item)))
      setHits((prev) => (prev ? prev.map((item) => (item.id === f.id ? { ...item, restored: true } : item)) : prev))
      if (job.direct_url) {
        handToIINA(job.direct_url)
        return
      }
      setDirectPlay({
        file_id: job.file_id || f.id,
        name: job.name || f.name,
        stream_url: job.stream_url,
      })
    } catch (err) {
      if (!(err instanceof ApiError)) notifyError((err as Error).message)
    } finally {
      setBusy('')
    }
  }

  async function toggleFavorite() {
    if (busy === 'favorite') return
    setBusy('favorite')
    try {
      if (favoriteID) {
        await apiDelete(`share-favorites/${favoriteID}`)
        setFavoriteID(0)
        notify(t('share.unfavorited'), 'info')
      } else {
        const created = await apiPost<{ id: number }>('share-favorites', {
          url: favoriteId ? undefined : url,
          share_id: favoriteId ? shareId : undefined,
          title,
          pass_code: passCode,
        })
        setFavoriteID(created.id ?? 0)
        notify(t('share.favorited'), 'info')
      }
    } catch (err) {
      if (!(err instanceof ApiError)) notifyError((err as Error).message)
    } finally {
      setBusy('')
    }
  }

  // 下载 first restores a copy into Pack From Shared (reusing one already
  // there), then hands the copy to the download queue.
  async function download(list: FileItem[]) {
    const videos = list.filter((f) => !isFolder(f) && isVideo(f))
    if (videos.length === 0) return
    setBusy('download')
    notify(t('vfav.restoring_for_download').replace('{n}', String(videos.length)), 'info')
    try {
      // Each copy lands on whichever account accepted the restore, and the
      // prepare job reports that account: queue the download for exactly it,
      // so the job never reaches for a default account the copy is not on.
      const copies: DownloadItem[] = []
      for (const f of videos) {
        const started = await apiPost<{ job_id: string }>('videos/prepare', {
          share_id: shareId,
          file_id: f.id,
        })
        const job = await waitForVideoJob(started.job_id, {
          get: (id) => apiGet(`videos/jobs/${encodeURIComponent(id)}`),
        })
        if (job.file_id)
          copies.push({
            file_id: job.file_id,
            account_id: job.account_id ?? '',
            share_id: shareId,
            share_file_id: f.id,
            share_name: f.name,
            share_owner: owner,
          })
      }
      notify(await queueDownloads(copies, lang), 'info')
      clearSelection()
    } catch (err) {
      if (!(err instanceof ApiError)) notifyError(downloadErrorMessage(err, lang))
    } finally {
      setBusy('')
    }
  }

  // 人工标记已下载 / 未下载 acts on the share identity of the selected files;
  // the server records or clears the history and the rows update in place.
  async function markPicked(list: FileItem[]) {
    const files = list.filter((f) => !isFolder(f))
    if (files.length === 0) return
    const downloaded = !files.every((f) => f.downloaded)
    setBusy('mark')
    try {
      notify(
        await markDownloads(
          files.map((f) => ({ share_id: shareId, file_id: f.id, name: f.name, owner })),
          downloaded,
          lang,
        ),
        'info',
      )
      const ids = new Set(files.map((f) => f.id))
      setItems((prev) => (prev ?? []).map((f) => (ids.has(f.id) ? { ...f, downloaded } : f)))
      setHits((prev) => (prev ? prev.map((f) => (ids.has(f.id) ? { ...f, downloaded } : f)) : prev))
      clearSelection()
    } catch (err) {
      if (!(err instanceof ApiError)) notifyError((err as Error).message)
    } finally {
      setBusy('')
    }
  }

  // 收藏视频 saves the selected videos with the share's code, so a later
  // 完整播放 from 视频收藏夹 never asks for it again.
  async function addVideoFavorites(list: FileItem[]) {
    if (list.length === 0) return
    setBusy('video-favorite')
    try {
      for (const f of list) {
        await apiPost('video-favorites', {
          share_id: shareId,
          file_id: f.id,
          name: f.name,
          size: f.size,
          owner,
          share_title: title,
          pass_code: passCode,
        })
      }
      // The listing was rendered before the save; mark the copies now so the
      // star badge appears without a refresh — in the folder rows and in
      // search results alike.
      const added = new Set(list.map((f) => f.id))
      setItems((prev) => (prev ?? []).map((f) => (added.has(f.id) ? { ...f, favorited: true } : f)))
      setHits((prev) => (prev ? prev.map((f) => (added.has(f.id) ? { ...f, favorited: true } : f)) : prev))
      notify(
        list.length === 1
          ? t('share.vfav_one').replace('{name}', list[0].name)
          : t('share.vfav_many').replace('{n}', String(list.length)),
        'info',
      )
      clearSelection()
    } catch (err) {
      if (!(err instanceof ApiError)) notifyError((err as Error).message)
    } finally {
      setBusy('')
    }
  }

  const single = picked.length === 1 ? picked[0] : null
  const pickedVideos = pickedFiles.filter((f) => isVideo(f))
  // 预览 acts on one video or image; 完整播放 only on one video. A folder, a
  // non-media row or a multi-select leaves them disabled rather than guessing.
  const singleMode = single ? previewMode(single) : null
  const singlePreviewable = singleMode ? single : null
  const singleVideo = singleMode === 'video' ? single : null

  return (
    <section className="file-page share-browser">
      {needPass ? (
        <form
          className="share-pass"
          onSubmit={(e) => {
            e.preventDefault()
            void open(passCode)
          }}
        >
          <p className="muted">{t('share.need_pass')}</p>
          <div className="dir-row">
            <input
              value={passCode}
              onChange={(e) => setPassCode(e.target.value)}
              placeholder={t('share.pass_placeholder')}
              aria-label={t('share.pass_placeholder')}
              autoFocus
            />
            <button type="submit" className="primary" disabled={opening || !passCode.trim()}>
              {opening ? t('share.opening') : t('share.open')}
            </button>
          </div>
        </form>
      ) : (
        <>
          <div className="fm-nav">
            {onHome && (
              <button
                className="icon-btn"
                type="button"
                onClick={onHome}
                title={t('share.home_title')}
                aria-label={t('share.home_title')}
              >
                <HomeIcon />
              </button>
            )}
            <button
              className="icon-btn"
              type="button"
              onClick={() => goTo(stack.length - 2)}
              disabled={stack.length === 0 || (rootSkipped && stack.length === 1)}
              title={t('share.up_title')}
              aria-label={t('share.up_title')}
            >
              ‹
            </button>
            <button
              className="icon-btn"
              type="button"
              onClick={() => void open(passCode, { force: true })}
              disabled={opening}
              title={t('common.refresh')}
              aria-label={t('common.refresh')}
            >
              <RefreshIcon />
            </button>
            <div className="crumb-box">
              <nav className="share-crumbs" aria-label={t('share.crumbs_label')}>
                <button
                  type="button"
                  onClick={() => goTo(-1)}
                  disabled={stack.length === 0 || rootSkipped}
                  title={t('share.root_title')}
                >
                  {title || t('share.fallback_title')}
                </button>
                {stack.map((c, i) => (
                  <span key={c.id} className="share-crumb">
                    ›
                    <button type="button" onClick={() => goTo(i)} disabled={i === stack.length - 1}>
                      {c.name}
                    </button>
                  </span>
                ))}
                {loading && <span className="muted small">{t('common.loading')}</span>}
              </nav>
            </div>
            <button
              className={favoriteID ? 'icon-btn fav-star active' : 'icon-btn fav-star'}
              type="button"
              disabled={!shareId || busy === 'favorite'}
              onClick={() => void toggleFavorite()}
              title={favoriteID ? t('share.unfavorite_title') : t('share.favorite_title')}
              aria-label={favoriteID ? t('share.unfavorite_title') : t('share.favorite_title')}
            >
              <StarIcon filled={favoriteID > 0} />
            </button>
            {/* A <form> of its own: a bare input joins Chrome's implicit
                "unowned" form, where the kept-alive Settings password field
                makes Chrome offer saved logins. See Favorites.tsx. */}
            <form className="fm-search" role="search" onSubmit={(e) => e.preventDefault()}>
              <SearchIcon />
              <input
                type="search"
                name="share-filter"
                autoComplete="off"
                placeholder={t('share.filter_placeholder')}
                aria-label={t('share.filter_placeholder')}
                value={q}
                onChange={(e) => setQ(e.target.value)}
              />
            </form>
          </div>

          {cacheNotice && (
            <p className="muted small fav-search-note">
              {t(cacheNotice.textKey)}
              {cacheNotice.updatedAt !== '' && (
                <> · {t('share.cache_updated').replace('{time}', dateText(cacheNotice.updatedAt))}</>
              )}
              {dirCache.refreshing === true || refreshInFlight ? (
                <> · {t('share.cache_refreshing')}</>
              ) : null}
            </p>
          )}

          <div className="fm-actions">
            <button
              className="btn-icon"
              type="button"
              disabled={!singlePreviewable}
              onClick={() => singlePreviewable && void preview(singlePreviewable)}
              title={singlePreviewable ? undefined : t('share.preview_image_only')}
            >
              <PlayIcon />
              {t('vfav.preview')}
            </button>
            <button
              className="btn-icon"
              type="button"
              disabled={!singleVideo || busy === 'prepare'}
              onClick={() => singleVideo && void fullPlay(singleVideo)}
              title={singleVideo ? t('vfav.fullplay_title') : t('share.fullplay_video_only')}
            >
              <DownloadIcon />
              {busy === 'prepare' ? t('vfav.preparing') : t('vfav.fullplay')}
            </button>
            <button
              className="btn-icon"
              type="button"
              disabled={picked.length === 0 || busy === 'restore'}
              onClick={() => void restore(picked)}
            >
              <RestoreIcon />
              {t('share.restore')}
            </button>
            <button
              className="btn-icon"
              type="button"
              disabled={pickedVideos.length === 0 || busy === 'download'}
              onClick={() => void download(picked)}
            >
              <DownloadIcon />
              {busy === 'download' ? t('vfav.preparing_download') : t('common.download')}
            </button>
            <button
              className="btn-icon"
              type="button"
              disabled={pickedFiles.length === 0 || busy === 'mark'}
              onClick={() => void markPicked(pickedFiles)}
              title={t('share.badge_downloaded')}
            >
              <DownloadedIcon />
              {markActionLabel(pickedFiles, lang) ?? t('download.mark_downloaded')}
            </button>
            <button
              className="btn-icon"
              type="button"
              disabled={pickedFiles.length === 0 || busy === 'video-favorite'}
              onClick={() => void addVideoFavorites(pickedFiles)}
            >
              <StarIcon />
              {t('share.favorite_videos')}
            </button>

            <span className="fm-spacer" />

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

          {searched && searchFailed ? (
            <p className="muted">{t('share.search_failed')}</p>
          ) : (
            items !== null &&
            shown.length === 0 &&
            !loading &&
            (!searched || hits !== null) && (
              <p className="muted">
                {!searched
                  ? (items?.length ?? 0) === 0
                    ? dirTruncated
                      ? t('share.indexing_empty')
                      : t('share.empty')
                    : t('files.no_match')
                  : t('share.search_empty_subtree')}
              </p>
            )
          )}

          {searched && !searchFailed && (
            <>
              {indexIncomplete && (
                <p className="muted small fav-search-note">{t('share.search_indexing')}</p>
              )}
              {onlyDescendants && (
                <p className="muted small fav-search-note">{t('share.search_empty_local')}</p>
              )}
              {resultNote && (
                <p className="muted small fav-search-note">
                  {t(resultNote.totalAtLeast ? 'share.search_truncated_at_least' : 'share.search_truncated')
                    .replace('{shown}', String(resultNote.shown))
                    .replace('{total}', String(resultNote.total))}
                </p>
              )}
            </>
          )}
          {!searched && dirTruncated && (
            <p className="muted small fav-search-note">{t('share.dir_truncated')}</p>
          )}

          <div className="file-body">
            {view === 'list' ? (
              <FileTable
                items={shown}
                selected={selected}
                onSelect={select}
                onOpen={openFile}
                badge={(f) => shareBadge(f, t)}
                pathOf={searched ? (f) => relativePathLabel((f as ShareSearchHit).path, stack) : undefined}
                thumbSrc={(f) => `${basePath}/api/${thumbPath(f.id, shareId)}`}
                hoverInfo={(f) => ({
                  share: title,
                  path: searched ? relativePathLabel((f as ShareSearchHit).path, stack) : undefined,
                })}
              />
            ) : (
              <FileGrid
                thumbSrc={(f) => `${basePath}/api/${thumbPath(f.id, shareId)}`}
                items={shown}
                selected={selected}
                onSelect={select}
                onOpen={openFile}
                onMenu={() => undefined}
                onDragStart={() => undefined}
                onDropOn={() => undefined}
                badge={(f) => shareBadge(f, t)}
                hoverInfo={(f) => ({
                  share: title,
                  path: searched ? relativePathLabel((f as ShareSearchHit).path, stack) : undefined,
                })}
              />
            )}
          </div>

          {!searched && pageToken !== '' && (
            <div className="share-more">
              <span className="muted small">
                {t('share.loaded_count').replace('{shown}', String(items?.length ?? 0)).replace('{total}', String(total))}
              </span>
              <button type="button" className="btn-icon" onClick={() => void loadMore()} disabled={loadingMore || loading}>
                {loadingMore ? t('share.loading_more') : t('share.load_more')}
              </button>
            </div>
          )}

          <StatusBar selected={ids.length} total={shown.length} />
        </>
      )}

      {playing && (
        <Player
          fileId={playing.id}
          name={playing.name}
          infoPath={`share/file?share_id=${encodeURIComponent(shareId)}&file_id=${encodeURIComponent(playing.id)}`}
          onClose={() => setPlaying(null)}
        />
      )}

      {directPlay && (
        <Player
          fileId={directPlay.file_id}
          name={directPlay.name}
          streamURL={directPlay.stream_url}
          onClose={() => setDirectPlay(null)}
        />
      )}

      {viewing && (
        <ImageViewer
          key={viewing}
          shareId={shareId}
          // The overlay walks exactly what the table/grid shows: the same
          // filtered and sorted rows, so arrows and the counter agree with the
          // visible order. imageWindow drops the folders and non-images.
          items={shown}
          startId={viewing}
          onClose={() => setViewing(null)}
        />
      )}
    </section>
  )
}
