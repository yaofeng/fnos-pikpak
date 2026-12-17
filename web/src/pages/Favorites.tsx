import { useCallback, useEffect, useRef, useState, type MouseEvent } from 'react'
import StatusBar from '../components/StatusBar'
import { Link } from 'react-router-dom'
import { dateText } from '../dates'
import {
  ApiError,
  apiDelete,
  apiGet,
  apiGetQuiet,
  apiPatch,
  apiPost,
  apiPostQuiet,
  basePath,
} from '../api'
import FileTable from '../components/FileTable'
import ImageViewer from '../components/ImageViewer'
import Player from '../components/Player'
import ShareBrowser from '../components/ShareBrowser'
import {
  BookmarkIcon,
  CheckIcon,
  DownloadIcon,
  DownloadedIcon,
  FolderIcon,
  GlobeIcon,
  PlayIcon,
  RefreshIcon,
  RestoreIcon,
  SearchIcon,
  SortIcon,
  StarIcon,
  TrashIcon,
} from '../components/icons'
import { openAction, previewMode, thumbPath, type FileItem } from '../files'
import { markActionLabel, markDownloads } from '../downloads'
import { openInIINA } from '../iina'
import { seedShareSession, shareRequest } from '../shareSession'
import {
  groupHitsByShare,
  openInitialPath,
  openLocationPath,
  relativePathLabel,
  searchResultNote,
  type PathNode,
  type ShareSearchHit,
  type ShareSearchPayload,
} from '../shareSearch'
import {
  favoriteCountText,
  favoriteSizeText,
  favoriteStatsHint,
  sortShareFavorites,
  type FavoriteSortDir,
  type FavoriteSortKey,
} from '../shares'
import { getLang, makeT } from '../i18n'
import { notify, notifyError } from '../toast'
import { confirmAction, promptAction } from '../dialog'
import { useFileSelection } from '../useFileSelection'
import { waitForVideoJob } from '../videoPrepare'

// A saved share, as the list route returns it. The pass code never comes back
// from the server; opening a favourite makes the server read the sealed one.
// The owner and the timestamps come from PikPak when the share was added or
// first visited; file_count/total_size are the recursive totals, counted in
// the background when the share is entered and cached for a day, with -1
// meaning "not counted or not countable".
type ShareFavorite = {
  id: number
  share_id: string
  title: string
  display_title: string
  protected: boolean
  created_at: string
  owner_name: string
  owner_avatar: string
  share_created_at: string
  expire_at: number
  file_count: number
  total_size: number
  stats_checked: boolean
}

function nameOf(fav: ShareFavorite): string {
  return fav.display_title || fav.title || fav.share_id
}

// The index status route answers one row per favourite. Progress is meaningful
// only while that share is crawling; indexed_at stays empty until a complete
// crawl has stamped it.
type ShareCacheStatusItem = {
  share_id: string
  share_title: string
  owner: string
  indexed_at: string
  attempted_at: string
  dirs: number
  entries: number
  truncated: boolean
  error: string
  crawling: boolean
  folders_done: number
  entries_done: number
}

type ShareCacheStatus = {
  items: ShareCacheStatusItem[]
  totals: { shares: number; dirs: number; entries: number }
}

// The signed stream answer share/file returns for one file. Videos preview on
// stream_url; direct_url appears only when 播放器 = IINA, which takes the
// original CDN link instead.
type ShareFileURLs = {
  file_id: string
  name: string
  stream_url: string
  download_url: string
  direct_url?: string
}

// The search route returns every favourite's hits when no share_id pins it to
// one share. total and truncated describe a page cut short by the limit.

// hitBadge marks the local state the index already knows about. 已下载 wins
// over 视频收藏 and 已转存, matching the share browser's own badge.
function hitBadge(f: FileItem, t: (key: string) => string) {
  if (f.downloaded) {
    return { icon: <DownloadedIcon size={13} />, title: t('share.badge_downloaded'), kind: 'downloaded' as const }
  }
  if (f.favorited) {
    return { icon: <StarIcon size={13} filled />, title: t('share.badge_star'), kind: 'star' as const }
  }
  if (f.restored) {
    return { icon: <CheckIcon size={13} />, title: t('vfav.restored_badge'), kind: 'restored' as const }
  }
  return null
}

function expireText(expireAt: number, forever: string): string {
  // -1 is PikPak's "never expires"; 0 means the response did not say.
  if (expireAt === -1) return forever
  if (expireAt > 0) return new Date(expireAt * 1000).toLocaleString()
  return '—'
}

export default function Favorites() {
  const t = makeT(getLang())
  const [items, setItems] = useState<ShareFavorite[] | null>(null)
  const [loading, setLoading] = useState(false)
  const [openFav, setOpenFav] = useState<ShareFavorite | null>(null)
  // openPath is where the share browser lands when a search hit opened it: a
  // directory hit's own path or a file hit's parent path.
  const [openPath, setOpenPath] = useState<PathNode[] | null>(null)
  const [adding, setAdding] = useState(false)
  const [newURL, setNewURL] = useState('')
  const [saving, setSaving] = useState(false)
  const [q, setQ] = useState('')
  // hits holds the index search's rows; null means no search is showing (or
  // the debounced request has not answered yet).
  const [hits, setHits] = useState<ShareSearchHit[] | null>(null)
  // searchMeta carries the server's total/truncated for the page on screen, so
  // a capped search can say how many matches it left out. total_at_least marks
  // a bounded short-word result whose total is a floor ("500+").
  const [searchMeta, setSearchMeta] = useState<{
    total: number
    truncated: boolean
    total_at_least?: boolean
  } | null>(null)
  // searchFailed separates a failed request from a real "no matches".
  const [searchFailed, setSearchFailed] = useState(false)
  // status is the per-favourite indexing state the progress line and the
  // "results may be incomplete" hint read.
  const [status, setStatus] = useState<ShareCacheStatus | null>(null)
  const [sortKey, setSortKey] = useState<FavoriteSortKey>('default')
  const [sortDir, setSortDir] = useState<FavoriteSortDir>('asc')
  const [busy, setBusy] = useState(false)
  // Bumped when a share closes: the server started counting it as it was
  // opened, so the list takes a few cached reads before settling.
  const [visitReload, setVisitReload] = useState(0)
  // Only the latest query may paint: a slower older answer is dropped.
  const searchSeq = useRef(0)
  // A status poll never piles up: a read still in flight skips the next tick.
  const statusBusy = useRef(false)
  // hitAction names the search-row action in flight, so its button shows the
  // progress word and the rest stay disabled until it settles.
  const [hitAction, setHitAction] = useState<'' | 'preview' | 'prepare' | 'restore' | 'favorite' | 'mark'>('')
  // playing carries a signed stream for the built-in player; video preview
  // and 完整播放 both land here.
  const [playing, setPlaying] = useState<{ file_id: string; name: string; stream_url: string } | null>(null)
  // viewer holds the image overlay's share and the rows it may cycle through.
  // Only that share's hits can be addressed: every signed URL is fetched
  // under one share_id.
  const [viewer, setViewer] = useState<{ shareId: string; startId: string; items: FileItem[] } | null>(null)

  // The list only reads the totals the server has cached. A share counted
  // for the first time — or recounted a day later — is visited from here, so
  // the next look shows its numbers.
  const load = useCallback(async () => {
    setLoading(true)
    try {
      const body = await apiGet<{ items: ShareFavorite[] }>('share-favorites')
      setItems(body.items ?? [])
    } catch (err) {
      if (!(err instanceof ApiError)) notifyError((err as Error).message)
      setItems([])
    } finally {
      setLoading(false)
    }
  }, [])

  // The status read is background information for the search line: a failure
  // keeps the last numbers instead of raising a toast on every poll.
  const fetchStatus = useCallback(async () => {
    if (statusBusy.current) return
    statusBusy.current = true
    try {
      setStatus(await apiGetQuiet<ShareCacheStatus>('share-cache/status'))
    } catch {
      // Search still works without the progress hint.
    } finally {
      statusBusy.current = false
    }
  }, [])

  // The status read has to follow the list response: GET /api/share-favorites
  // is what enqueues due crawls, so a status read that wins that race reports
  // nothing crawling and no polling ever starts. Awaiting the list keeps the
  // first-open progress line alive.
  const reload = useCallback(async () => {
    await load()
    void fetchStatus()
  }, [load, fetchStatus])

  useEffect(() => {
    void reload()
  }, [reload])

  const crawling = (status?.items ?? []).some((item) => item.crawling)

  // While a share is being indexed the numbers move; poll until every crawl
  // settles. The effect's cleanup stops the timer when none is crawling and
  // when the page unmounts.
  useEffect(() => {
    if (!crawling) return
    const timer = window.setInterval(() => {
      void fetchStatus()
    }, 2000)
    return () => window.clearInterval(timer)
  }, [crawling, fetchStatus])

  // A non-empty q searches every favourite's index: names come from SQLite, so
  // a hit can live in any share and any folder. The query is debounced, and a
  // sequence number keeps an older answer from painting over a newer one. The
  // input clears the old rows as it changes, so this effect only schedules.
  useEffect(() => {
    const needle = q.trim()
    if (!needle) {
      searchSeq.current++
      return
    }
    const seq = ++searchSeq.current
    const timer = setTimeout(() => {
      void (async () => {
        try {
          const page = await apiGet<ShareSearchPayload>(
            `share-cache/search?q=${encodeURIComponent(needle)}&limit=500`,
          )
          if (seq !== searchSeq.current) return
          setHits((page.items ?? []).map((hit) => ({ ...hit, id: hit.file_id })))
          setSearchMeta({
            total: page.total ?? page.items?.length ?? 0,
            truncated: page.truncated === true,
            total_at_least: page.total_at_least === true,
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
  }, [q])

  // Coming back from a share, its count may still be running in the
  // background. Re-read the cache a few times instead of leaving the row
  // blank until the next manual refresh; every read is cache-only.
  useEffect(() => {
    if (!visitReload) return
    let cancelled = false
    const tick = async (attempt: number) => {
      await new Promise((resolve) => setTimeout(resolve, 2000))
      if (cancelled || attempt > 3) return
      try {
        const body = await apiGet<{ items: ShareFavorite[] }>('share-favorites')
        if (cancelled) return
        const list = body.items ?? []
        setItems(list)
        if (list.some((fav) => !fav.stats_checked)) void tick(attempt + 1)
      } catch {
        // Keep the list as it stands.
      }
    }
    void tick(1)
    return () => {
      cancelled = true
    }
  }, [visitReload])

  // A non-empty q has become an index search; the favourite table itself is
  // only shown (and only sorted) while the box is empty.
  const searched = q.trim() !== ''
  const shown = sortShareFavorites(items ?? [], sortKey, sortDir)
  const order = shown.map((fav) => String(fav.id))
  const { selected, select, clear } = useFileSelection(order)
  const picked = shown.filter((fav) => selected.has(String(fav.id)))
  const one = picked.length === 1 ? picked[0] : null

  // The search rows keep their own selection: a hit's id is its file_id.
  const hitOrder = (hits ?? []).map((hit) => hit.id)
  const { selected: hitSelected, select: selectHit, clear: clearHits } = useFileSelection(hitOrder)
  const pickedHits = (hits ?? []).filter((hit) => hitSelected.has(hit.id))
  const pickedHitVideos = pickedHits.filter((hit) => previewMode(hit) === 'video')
  const oneHit = pickedHits.length === 1 ? pickedHits[0] : null
  const oneHitMode = oneHit ? previewMode(oneHit) : null
  // 预览 acts on one image or video; 完整播放 only on one video. A folder, a
  // non-media row or a multi-select leaves them disabled rather than guessing.
  const previewHitTarget = oneHitMode ? oneHit : null
  const playingHit = oneHitMode === 'video' ? oneHit : null

  // Progress sums the shares still crawling; the rest report zero. A share
  // that has never completed a crawl has an empty indexed_at.
  const foldersDone = (status?.items ?? []).reduce((n, item) => n + (item.crawling ? item.folders_done : 0), 0)
  const entriesDone = (status?.items ?? []).reduce((n, item) => n + (item.crawling ? item.entries_done : 0), 0)
  const anyUnindexed = (status?.items ?? []).some((item) => !item.indexed_at)
  // A capped search page leaves matches out; say how many so the count in the
  // status bar is not mistaken for every match.
  const resultNote = hits ? searchResultNote(searchMeta, hits.length) : null

  async function addShare() {
    const url = newURL.trim()
    if (!url) return
    setSaving(true)
    try {
      await apiPost('share-favorites', { url })
      setNewURL('')
      setAdding(false)
      notify(t('favorites.added'), 'info')
      await load()
      void fetchStatus()
    } catch (err) {
      if (!(err instanceof ApiError)) notifyError((err as Error).message)
    } finally {
      setSaving(false)
    }
  }

  // Renaming is local only: it changes how this list shows the share, never
  // the share itself. An empty prompt restores the share's own title.
  async function rename(fav: ShareFavorite) {
    const next = await promptAction(t('favorites.rename_prompt'), nameOf(fav))
    if (next === null) return
    setBusy(true)
    try {
      const updated = await apiPatch<ShareFavorite>(`share-favorites/${fav.id}`, { title: next.trim() })
      setItems((prev) => (prev ?? []).map((f) => (f.id === fav.id ? { ...f, display_title: updated.display_title } : f)))
      notify(next.trim() ? t('favorites.renamed') : t('favorites.name_restored'), 'info')
    } catch (err) {
      if (!(err instanceof ApiError)) notifyError((err as Error).message)
    } finally {
      setBusy(false)
    }
  }

  async function remove(list: ShareFavorite[]) {
    if (list.length === 0) return
    const label =
      list.length === 1
        ? t('favorites.one_label').replace('{name}', nameOf(list[0]))
        : t('favorites.count_label').replace('{n}', String(list.length))
    if (!(await confirmAction(t('favorites.confirm_remove').replace('{label}', label)))) return
    setBusy(true)
    try {
      for (const fav of list) await apiDelete(`share-favorites/${fav.id}`)
      setItems((prev) => (prev ?? []).filter((f) => !list.some((gone) => gone.id === f.id)))
      clear()
      notify(t('favorites.removed').replace('{label}', label), 'info')
    } catch (err) {
      if (!(err instanceof ApiError)) notifyError((err as Error).message)
    } finally {
      setBusy(false)
    }
  }

  // Double click opens the share itself; the star beside the address bar in
  // that view adds or removes the favourite.
  function open(fav: ShareFavorite) {
    setOpenFav(fav)
    setOpenPath(null)
  }

  // A double click follows the shared file rule: a directory hit opens its
  // favourite at the hit's location, a video full-plays in place, an image
  // opens the overlay, and anything else does nothing. File hits no longer
  // jump to the folder that holds them. A hit whose favourite has since been
  // removed has nowhere to go.
  function openHit(f: FileItem) {
    const hit = f as ShareSearchHit
    switch (openAction(hit)) {
      case 'folder': {
        const fav = (items ?? []).find((item) => item.share_id === hit.share_id)
        if (!fav) return
        setOpenFav(fav)
        setOpenPath(openInitialPath(hit, true))
        return
      }
      case 'video':
        void fullPlayHit(hit)
        return
      case 'image':
        void previewHit(hit)
        return
      case 'none':
        return
    }
  }

  // 打开所在位置 always lands on the folder that holds the hit (a folder hit
  // lands on itself), independent of the file's double-click action.
  function openLocation(f: FileItem) {
    const hit = f as ShareSearchHit
    const fav = (items ?? []).find((item) => item.share_id === hit.share_id)
    if (!fav) return
    setOpenFav(fav)
    setOpenPath(openLocationPath(hit))
  }

  function closeShare() {
    setOpenFav(null)
    setOpenPath(null)
    void reload()
    setVisitReload((n) => n + 1)
  }

  function handToIINA(directURL: string) {
    openInIINA(directURL)
    notify(t('vfav.iina_hint'), 'info')
  }

  // 预览 plays a video through the share's own signed stream (nothing is
  // restored) and opens an image in the overlay.
  async function previewHit(hit: ShareSearchHit) {
    const mode = previewMode(hit)
    if (!mode) return
    if (mode === 'image') {
      // Arrow keys and the counter follow this share's hits only: every
      // signed URL is requested under one share_id.
      setViewer({
        shareId: hit.share_id,
        startId: hit.id,
        items: (hits ?? []).filter((row) => row.share_id === hit.share_id),
      })
      return
    }
    setHitAction('preview')
    try {
      const got = await shareRequest(hit.share_id, (quiet) => {
        const path = `share/file?share_id=${encodeURIComponent(hit.share_id)}&file_id=${encodeURIComponent(hit.id)}`
        return quiet ? apiGetQuiet<ShareFileURLs>(path) : apiGet<ShareFileURLs>(path)
      })
      if (got.direct_url) {
        handToIINA(got.direct_url)
        return
      }
      setPlaying({ file_id: hit.id, name: hit.name, stream_url: got.stream_url })
    } catch {
      // shareRequest already reported the failure.
    } finally {
      setHitAction('')
    }
  }

  // 完整播放 restores the video into Pack From Shared and plays that copy.
  // The prepare job needs the share's pass-code session, which a search result
  // has no browser holding open, so the session is seeded first.
  async function fullPlayHit(hit: ShareSearchHit) {
    if (previewMode(hit) !== 'video') return
    setHitAction('prepare')
    notify(t('vfav.restoring'), 'info')
    try {
      await seedShareSession(hit.share_id)
      const started = await apiPost<{ job_id: string }>('videos/prepare', {
        share_id: hit.share_id,
        file_id: hit.id,
      })
      const job = await waitForVideoJob(started.job_id, {
        get: (id) => apiGet(`videos/jobs/${encodeURIComponent(id)}`),
      })
      if (!job.stream_url) throw new Error(t('vfav.prepare_no_stream'))
      // The copy now sits in Pack From Shared, so the badge is earned without
      // another listing.
      setHits((prev) =>
        prev ? prev.map((row) => (row.id === hit.id ? { ...row, restored: true } : row)) : prev,
      )
      if (job.direct_url) {
        handToIINA(job.direct_url)
        return
      }
      setPlaying({
        file_id: job.file_id || hit.id,
        name: job.name || hit.name,
        stream_url: job.stream_url,
      })
    } catch (err) {
      if (!(err instanceof ApiError)) notifyError((err as Error).message)
    } finally {
      setHitAction('')
    }
  }

  // 转存 acts per share: the route restores one share's files at a time, so a
  // selection spanning favourites is grouped and sent once per share.
  async function restoreHits(list: ShareSearchHit[]) {
    if (list.length === 0) return
    setHitAction('restore')
    try {
      const accounts = new Set<string>()
      let restored = 0
      for (const [shareId, group] of groupHitsByShare(list)) {
        const body = { share_id: shareId, file_ids: group.map((hit) => hit.id) }
        const res = await shareRequest(shareId, (quiet) =>
          quiet
            ? apiPostQuiet<{ account_name?: string }>('share/restore', body)
            : apiPost<{ account_name?: string }>('share/restore', body),
        )
        restored += group.length
        if (res.account_name) accounts.add(res.account_name)
      }
      const account = [...accounts].join(', ')
      notify(
        list.length === 1
          ? t('share.restored_one').replace('{name}', list[0].name).replace('{account}', account)
          : t('share.restored_many').replace('{n}', String(restored)).replace('{account}', account),
        'info',
      )
      const done = new Set(list.map((hit) => hit.id))
      setHits((prev) => (prev ? prev.map((row) => (done.has(row.id) ? { ...row, restored: true } : row)) : prev))
      clearHits()
    } catch {
      // shareRequest already reported the failure.
    } finally {
      setHitAction('')
    }
  }

  // 收藏视频 saves the selected videos. A favourite share already holds its
  // sealed pass code, so the request leaves it out and the server reads it.
  // 人工标记已下载 / 未下载 on search results; owner comes from the favourite
  // rows the hits were searched across.
  async function markHits(list: ShareSearchHit[]) {
    if (list.length === 0) return
    const downloaded = !list.every((h) => h.downloaded)
    setHitAction('mark')
    try {
      const ownerOf = (shareID: string) =>
        (items ?? []).find((row) => row.share_id === shareID)?.owner_name ?? ''
      notify(
        await markDownloads(
          list.map((h) => ({ share_id: h.share_id, file_id: h.id, name: h.name, owner: ownerOf(h.share_id) })),
          downloaded,
          getLang(),
        ),
        'info',
      )
      const ids = new Set(list.map((h) => h.id))
      setHits((prev) => (prev ? prev.map((row) => (ids.has(row.id) ? { ...row, downloaded } : row)) : prev))
      clearHits()
    } catch (err) {
      if (!(err instanceof ApiError)) notifyError((err as Error).message)
    } finally {
      setHitAction('')
    }
  }

  async function favoriteHits(list: ShareSearchHit[]) {
    if (list.length === 0) return
    setHitAction('favorite')
    try {
      for (const hit of list) {
        const fav = (items ?? []).find((row) => row.share_id === hit.share_id)
        await apiPost('video-favorites', {
          share_id: hit.share_id,
          file_id: hit.id,
          name: hit.name,
          size: hit.size,
          owner: fav?.owner_name ?? '',
          share_title: hit.share_title,
        })
      }
      const added = new Set(list.map((hit) => hit.id))
      setHits((prev) => (prev ? prev.map((row) => (added.has(row.id) ? { ...row, favorited: true } : row)) : prev))
      notify(
        list.length === 1
          ? t('share.vfav_one').replace('{name}', list[0].name)
          : t('share.vfav_many').replace('{n}', String(list.length)),
        'info',
      )
      clearHits()
    } catch (err) {
      if (!(err instanceof ApiError)) notifyError((err as Error).message)
    } finally {
      setHitAction('')
    }
  }

  // The search box drives the index, not a local filter: typing drops the old
  // hits so the pending state shows instead of the previous query's rows.
  function changeQuery(value: string) {
    setQ(value)
    setHits(null)
    setSearchMeta(null)
    setSearchFailed(false)
    clearHits()
  }

  function refresh() {
    void reload()
  }

  if (openFav !== null) {
    // The share opens as the page itself, laid out exactly like 我的文件; the
    // list reloads when it closes, since the star can add or remove favourites.
    return (
      <ShareBrowser
        key={openFav.id}
        favoriteId={openFav.id}
        initialTitle={nameOf(openFav)}
        initialPath={openPath ?? undefined}
        onHome={closeShare}
      />
    )
  }

  return (
    <section className="file-page">
      <div className="fm-nav">
        <button
          className="icon-btn"
          type="button"
          onClick={refresh}
          disabled={loading}
          title={t('common.refresh')}
          aria-label={t('common.refresh')}
        >
          <RefreshIcon />
        </button>
        <div className="crumb-box">
          <span className="fm-title">{t('favorites.title')}</span>
        </div>
        {/* The box is a <form> of its own, not a bare input. Chrome groups every
            form-less field into the page's implicit "unowned" form, and the
            kept-alive Settings page leaves a type="password" field (the search
            API key) in that same group — which made Chrome read this box as the
            username of a login form and offer saved passwords. The web-search
            box never did: it already sits in its own <form>. */}
        <form className="fm-search" role="search" onSubmit={(e) => e.preventDefault()}>
          <SearchIcon />
          <input
            type="search"
            name="favorites-file-search"
            autoComplete="off"
            placeholder={t('favorites.search_placeholder')}
            aria-label={t('favorites.search_placeholder')}
            value={q}
            onChange={(e) => changeQuery(e.target.value)}
          />
        </form>
      </div>

      <div className="fm-actions">
        <button className="btn-icon" type="button" onClick={() => setAdding((v) => !v)}>
          <BookmarkIcon />
          {t('favorites.add')}
        </button>
        <Link to="/search" className="btn-icon">
          <GlobeIcon />
          {t('favorites.go_search')}
        </Link>
        {/* A search result spans every favourite, so its toolbar acts on the
            selected hits: media preview/playback, restore and video favorite
            each route to the hit's own share. Selection, rename and sort
            belong to the favourite table and stay out of the way. */}
        {searched ? (
          <>
            <button
              className="btn-icon"
              type="button"
              disabled={!previewHitTarget || hitAction !== ''}
              onClick={() => previewHitTarget && void previewHit(previewHitTarget)}
              title={previewHitTarget ? undefined : t('share.preview_image_only')}
            >
              <PlayIcon />
              {t('vfav.preview')}
            </button>
            <button
              className="btn-icon"
              type="button"
              disabled={!playingHit || hitAction !== ''}
              onClick={() => playingHit && void fullPlayHit(playingHit)}
              title={playingHit ? t('vfav.fullplay_title') : t('share.fullplay_video_only')}
            >
              <DownloadIcon />
              {hitAction === 'prepare' ? t('vfav.preparing') : t('vfav.fullplay')}
            </button>
            <button
              className="btn-icon"
              type="button"
              disabled={pickedHits.length === 0 || hitAction !== ''}
              onClick={() => void restoreHits(pickedHits)}
            >
              <RestoreIcon />
              {t('share.restore')}
            </button>
            <button
              className="btn-icon"
              type="button"
              disabled={pickedHits.length === 0 || hitAction !== ''}
              onClick={() => void markHits(pickedHits)}
              title={t('share.badge_downloaded')}
            >
              <DownloadedIcon />
              {markActionLabel(pickedHits, getLang()) ?? t('download.mark_downloaded')}
            </button>
            <button
              className="btn-icon"
              type="button"
              disabled={pickedHitVideos.length === 0 || hitAction !== ''}
              onClick={() => void favoriteHits(pickedHitVideos)}
            >
              <StarIcon />
              {t('share.favorite_videos')}
            </button>
            <button
              className="btn-icon"
              type="button"
              disabled={!oneHit || hitAction !== ''}
              onClick={() => oneHit && openLocation(oneHit)}
            >
              <FolderIcon />
              {t('favorites.open_location')}
            </button>
          </>
        ) : (
          <>
            <button
              className="btn-icon"
              type="button"
              disabled={!one || busy}
              onClick={() => one && void rename(one)}
            >
              {t('account.rename')}
            </button>
            <button
              className="btn-icon"
              type="button"
              disabled={picked.length === 0 || busy}
              onClick={() => void remove(picked)}
            >
              <TrashIcon />
              {t('common.delete')}
            </button>

            <span className="fm-spacer" />

            <label className="fm-pick">
              <SortIcon />
              <select
                value={`${sortKey}:${sortDir}`}
                onChange={(e) => {
                  const [k, d] = e.target.value.split(':')
                  setSortKey(k as FavoriteSortKey)
                  setSortDir(d as FavoriteSortDir)
                }}
                aria-label={t('favorites.sort_label')}
              >
                <option value="default:asc">{t('favorites.sort_default')}</option>
                <option value="name:asc">{t('favorites.col_name')} ↑</option>
                <option value="name:desc">{t('favorites.col_name')} ↓</option>
                <option value="owner:asc">{t('favorites.col_owner')} ↑</option>
                <option value="owner:desc">{t('favorites.col_owner')} ↓</option>
                <option value="count:desc">{t('favorites.col_count')} ↓</option>
                <option value="count:asc">{t('favorites.col_count')} ↑</option>
                <option value="size:desc">{t('favorites.col_size')} ↓</option>
                <option value="size:asc">{t('favorites.col_size')} ↑</option>
                <option value="shared:desc">{t('favorites.col_shared')} ↓</option>
                <option value="shared:asc">{t('favorites.col_shared')} ↑</option>
                <option value="expire:asc">{t('favorites.col_expire')} ↑</option>
                <option value="expire:desc">{t('favorites.col_expire')} ↓</option>
              </select>
            </label>
          </>
        )}
      </div>

      {adding && (
        <form
          className="fav-add"
          onSubmit={(e) => {
            e.preventDefault()
            void addShare()
          }}
        >
          <input
            value={newURL}
            onChange={(e) => setNewURL(e.target.value)}
            placeholder={t('favorites.url_placeholder')}
            aria-label={t('favorites.url_label')}
          />
          <button type="submit" className="primary" disabled={!newURL.trim() || saving}>
            {saving ? t('settings.saving') : t('settings.save')}
          </button>
          <button type="button" onClick={() => { setAdding(false); setNewURL('') }}>
            {t('common.cancel')}
          </button>
        </form>
      )}

      <div className="file-body">
        {searched ? (
          <>
            {crawling && (
              <p className="muted small fav-search-note">
                {t('favorites.search_indexing')
                  .replace('{folders}', String(foldersDone))
                  .replace('{entries}', String(entriesDone))}
              </p>
            )}
            {!crawling && anyUnindexed && (
              <p className="muted small fav-search-note">{t('favorites.search_incomplete')}</p>
            )}
            {resultNote && (
              <p className="muted small fav-search-note">
                {t(resultNote.totalAtLeast ? 'favorites.search_truncated_at_least' : 'favorites.search_truncated')
                  .replace('{shown}', String(resultNote.shown))
                  .replace('{total}', String(resultNote.total))}
              </p>
            )}
            {searchFailed ? (
              <p className="muted">{t('favorites.search_failed')}</p>
            ) : hits === null ? (
              <p className="muted">{t('common.loading')}</p>
            ) : hits.length === 0 ? (
              <p className="muted">{t('favorites.search_empty')}</p>
            ) : (
              <FileTable
                items={hits}
                selected={hitSelected}
                onSelect={selectHit}
                onOpen={openHit}
                badge={(f) => hitBadge(f, t)}
                pathOf={(f) => relativePathLabel((f as ShareSearchHit).path, [])}
                shareOf={(f) => (f as ShareSearchHit).share_title}
                thumbSrc={(f) => `${basePath}/api/${thumbPath(f.id, (f as ShareSearchHit).share_id)}`}
                hoverInfo={(f) => ({
                  share: (f as ShareSearchHit).share_title,
                  path: relativePathLabel((f as ShareSearchHit).path, []),
                })}
              />
            )}
          </>
        ) : items === null || (loading && (items ?? []).length === 0) ? (
          <p className="muted">{t('common.loading')}</p>
        ) : (items ?? []).length === 0 ? (
          <div className="empty-state">
            <BookmarkIcon size={28} />
            <p>{t('favorites.empty')}</p>
            <p className="muted small">
              {t('favorites.empty_hint')}
            </p>
          </div>
        ) : (
          <table className="file-table fav-table">
            <thead>
              <tr>
                <th>{t('favorites.col_name')}</th>
                <th>{t('favorites.col_owner')}</th>
                <th className="col-size">{t('favorites.col_count')}</th>
                <th className="col-size">{t('favorites.col_size')}</th>
                <th className="col-time">{t('favorites.col_shared')}</th>
                <th className="col-time">{t('favorites.col_expire')}</th>
              </tr>
            </thead>
            <tbody>
              {shown.map((fav, index) => (
                <tr
                  key={fav.id}
                  className={selected.has(String(fav.id)) ? 'selected' : ''}
                  onClick={(e: MouseEvent) => select(index, e)}
                  onDoubleClick={() => open(fav)}
                >
                  <td>
                    <span className="shine-name">
                      <BookmarkIcon size={16} />
                      <span title={nameOf(fav)}>{nameOf(fav)}</span>
                    </span>
                    {fav.protected && <span className="badge-lock">{t('favorites.protected')}</span>}
                  </td>
                  <td>
                    <span className="fav-owner">
                      {fav.owner_avatar ? (
                        <img
                          className="fav-avatar"
                          src={`${basePath}/api/share-favorites/${fav.id}/avatar`}
                          alt=""
                          loading="lazy"
                          onError={(e) => {
                            e.currentTarget.style.visibility = 'hidden'
                          }}
                        />
                      ) : (
                        <span className="fav-avatar blank" aria-hidden="true" />
                      )}
                      <span>{fav.owner_name || '—'}</span>
                    </span>
                  </td>
                  <td className="col-size muted small" title={favoriteStatsHint(fav) || undefined}>
                    {favoriteCountText(fav)}
                  </td>
                  <td className="col-size muted small" title={favoriteStatsHint(fav) || undefined}>
                    {favoriteSizeText(fav)}
                  </td>
                  <td className="col-time muted small">{dateText(fav.share_created_at)}</td>
                  <td className="col-time muted small">{expireText(fav.expire_at, t('favorites.forever'))}</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </div>

      {playing && (
        <Player
          fileId={playing.file_id}
          name={playing.name}
          streamURL={playing.stream_url}
          onClose={() => setPlaying(null)}
        />
      )}

      {viewer && (
        <ImageViewer
          key={`${viewer.shareId}:${viewer.startId}`}
          shareId={viewer.shareId}
          items={viewer.items}
          startId={viewer.startId}
          onClose={() => setViewer(null)}
          onSessionMissing={() => seedShareSession(viewer.shareId)}
        />
      )}

      <StatusBar selected={searched ? pickedHits.length : picked.length} total={searched ? (hits?.length ?? 0) : (items ?? []).length} />
    </section>
  )
}
