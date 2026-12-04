import { useCallback, useEffect, useRef, useState } from 'react'
import { apiDelete, apiGet, apiGetQuiet, apiPost, basePath, ApiError } from '../api'
import { accountLabel } from '../accounts'
import { useAccounts } from '../AccountContext'
import { downloadErrorMessage, queueDownloads, type DownloadItem } from '../downloads'
import { readDir, writeDir } from '../dirCache'
import { reopenKey, shouldSkipReopen } from '../reopen'
import { iinaURL } from '../iina'
import { waitForVideoJob } from '../videoPrepare'
import { filterFiles, isFolder, isVideo, sortFiles, thumbPath, type FileItem, type SortDir, type SortKey } from '../files'
import { onlyFolderEntry, shareBadgeKind, shareDirKey } from '../shares'
import { getLang, makeT } from '../i18n'
import { notify, notifyError } from '../toast'
import { useFileSelection } from '../useFileSelection'
import FileGrid from './FileGrid'
import FileTable from './FileTable'
import Player from './Player'
import StatusBar from './StatusBar'
import {
  CheckIcon,
  DownloadIcon,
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
type ShareInfo = {
  share_id: string
  title: string
  owner?: string
  protected: boolean
  items: FileItem[]
  next_page_token: string
}

type SharePage = { items: FileItem[]; next_page_token: string }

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

// ShareCacheEntry is the dirCache shape for one share folder's listing. The
// root entry doubles as the share's hydration record: open() rebuilds the
// whole browser from it (share meta, protected flag, stepped-through root),
// so those fields ride along on the root and a protected share's revisit can
// paint instantly before its shorter-lived server session is re-checked.
// Folder entries need only items and token.
type ShareCacheEntry = {
  items: FileItem[] | null
  token: string
  shareId?: string
  title?: string
  owner?: string
  protected?: boolean
  rootSkipped?: boolean
  skipId?: string
  skipName?: string
}

// shareBadge marks the videos the app already knows. 已收藏 wins over
// 已转存: see shareBadgeKind.
function shareBadge(f: FileItem, t: (key: string) => string) {
  switch (shareBadgeKind(Boolean(f.restored), Boolean(f.favorited))) {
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
}: {
  url?: string
  favoriteId?: number
  initialTitle?: string
  // initialPassCode reopens a share whose tab was switched away: the code was
  // already typed and accepted, so asking for it again would be churn.
  initialPassCode?: string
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
  const [stack, setStack] = useState<Crumb[]>([])
  // rootSkipped says the share's root held one folder and was stepped through;
  // going "up" from that folder would only show a level with no choice.
  const [rootSkipped, setRootSkipped] = useState(false)
  const [loading, setLoading] = useState(false)
  const [busy, setBusy] = useState('')
  const [playing, setPlaying] = useState<FileItem | null>(null)
  // directPlay carries a prepared copy's signed URL straight into the player.
  const [directPlay, setDirectPlay] = useState<{ file_id: string; name: string; stream_url: string } | null>(null)
  // The star in the address bar toggles this share's 分享收藏, like the star
  // in a browser: filled when saved, click again to remove.
  const [favoriteID, setFavoriteID] = useState(favoriteId ?? 0)

  // The toolbars follow 我的文件: a local filter, a sort key, and the view.
  const [q, setQ] = useState('')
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

  // Cache keys are per share and per folder; the source tells shares apart the
  // way the open URL does (favourite id, else the raw url).
  const cacheSource = favoriteId ? String(favoriteId) : (url ?? '')
  // stackRef mirrors the crumb stack for code that settles late (the
  // protected-share revalidate): it compares the depth it fired at against
  // the depth now, and only rewrites the view when the user has not moved.
  const stackRef = useRef(stack)
  stackRef.current = stack
  // reqId orphans listing requests a cache hit superseded: their late
  // responses must never paint over the rows a newer view already chose.
  const reqId = useRef(0)

  const open = useCallback(
    async (code: string, opts?: { force?: boolean }) => {
      const rootKey = shareDirKey(cacheSource, '')
      if (!opts?.force) {
        // A fresh root entry rebuilds the whole browser with zero requests:
        // the rows a previous visit fetched are this visit's rows. A
        // protected share re-checks its shorter-lived server session behind
        // the cached view; see revalidate. Only a fresh entry hydrates — a
        // stale one falls through to the API flow, so a day-old listing can
        // never pose as current, and a pass-form flow is never clobbered.
        const cached = readDir<ShareCacheEntry>(rootKey)
        if (cached?.fresh) {
          const entry = cached.entry.value
          const name = entry.title || fallbackTitle.current || t('share.fallback_title')
          setShareId(entry.shareId ?? '')
          setTitle(name)
          setOwner(entry.owner ?? '')
          setNeedPass(false)
          setPassCode(code)
          if (entry.rootSkipped && entry.skipId) {
            // The root was a single folder: step through it again, its own
            // listing replaying through the same cache-first loadFolder.
            setItems(null)
            setStack([{ id: entry.skipId, name: entry.skipName ?? '' }])
            setRootSkipped(true)
            void loadFolder(entry.skipId, entry.shareId ?? '')
          } else {
            setItems(entry.items ?? [])
            setStack([])
            setRootSkipped(false)
            setQ('')
          }
          callbacks.current.onState?.({ title: name, passCode: code, protected: entry.protected ?? false, owner: entry.owner ?? '' })
          callbacks.current.onTitle?.(name)
          if (entry.protected) void revalidate(code)
          return
        }
      }
      // The API path owns the view from here: orphan any listing request a
      // previous view left in flight, so its response cannot land after the
      // refetch and paint subfolder rows over the fresh root.
      reqId.current++
      setOpening(true)
      try {
        const base = favoriteId
          ? `share?favorite_id=${favoriteId}`
          : `share?url=${encodeURIComponent(url ?? '')}`
        const suffix = !favoriteId && code ? `&pass_code=${encodeURIComponent(code)}` : ''
        // Opening a protected share answers pass_code_required first: that is
        // the form, not a failure to shout about.
        const info = await apiGetQuiet<ShareInfo>(base + suffix)
        const name = info.title || fallbackTitle.current || t('share.fallback_title')
        const rootItems = info.items ?? []
        // A root that is a single folder is stepped through: the browser
        // opens that folder and offers no way back to the level above it.
        const skip = onlyFolderEntry(rootItems, info.next_page_token ?? '')
        // Write through before painting: the next revisit hydrates from this
        // entry, meta and skip shape included.
        writeDir<ShareCacheEntry>(rootKey, {
          items: skip ? null : rootItems,
          token: info.next_page_token ?? '',
          shareId: info.share_id,
          title: name,
          owner: info.owner ?? '',
          protected: info.protected,
          rootSkipped: Boolean(skip),
          skipId: skip?.id,
          skipName: skip?.name,
        })
        setShareId(info.share_id)
        setTitle(name)
        setOwner(info.owner ?? '')
        setItems(skip ? null : rootItems)
        setStack(skip ? [{ id: skip.id, name: skip.name }] : [])
        setRootSkipped(Boolean(skip))
        setQ('')
        if (skip) void loadFolder(skip.id, info.share_id, { force: opts?.force })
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
    [url, favoriteId, cacheSource],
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

  // dirKey names the cache slot of whatever folder the given stack shows:
  // its top crumb, or the share root when the stack is empty. The
  // stepped-through root keeps its skip folder as stack[0], so the pairing
  // of rootSkipped with a non-empty stack always holds.
  function dirKey(of: Crumb[]): string {
    return of.length
      ? shareDirKey(cacheSource, of[of.length - 1].id)
      : shareDirKey(cacheSource, '')
  }

  // writeItems stores one folder's listing. The root entry doubles as the
  // hydration record (share meta, protected, rootSkipped), so a root rewrite
  // merges over that meta instead of dropping it.
  function writeItems(key: string, rows: FileItem[]) {
    const prev = key === dirKey([]) ? readDir<ShareCacheEntry>(key)?.entry.value : undefined
    writeDir<ShareCacheEntry>(key, { ...prev, items: rows, token: '' })
  }

  async function loadFolder(parentId: string, sid = shareId, opts?: { force?: boolean }) {
    const key = shareDirKey(cacheSource, parentId)
    // force skips the replay and fetches outright, so a 刷新 that already
    // refetched the root cannot then show a day-old skip folder from the
    // cache — the refreshed listing must be the fetched one.
    if (!opts?.force) {
      const cached = readDir<ShareCacheEntry>(key)
      if (cached) {
        // A hit repaints outright and settles the loading flag an orphaned
        // request was still holding: a replay never spins. A stale one gets a
        // quiet refresh behind the replayed rows; a fresh one is done.
        reqId.current++
        setLoading(false)
        setItems(cached.entry.value.items ?? [])
        setQ('')
        if (!cached.fresh) void refreshFolder(key, parentId, sid, reqId.current)
        return
      }
    }
    const id = ++reqId.current
    setLoading(true)
    try {
      const page = await apiGet<SharePage>(
        `share/files?share_id=${encodeURIComponent(sid)}&parent_id=${encodeURIComponent(parentId)}`,
      )
      if (id !== reqId.current) return
      setItems(page.items ?? [])
      setQ('')
      writeItems(key, page.items ?? [])
    } catch (err) {
      if (id !== reqId.current) return
      if (err instanceof ApiError && err.code === 'share_session_missing') {
        // The server forgot the session (restart): reopen with the code that
        // already worked, straight to the API so a fresh cache entry cannot
        // stand in for the session the server just lost.
        void open(passCode, { force: true })
        return
      }
      if (!(err instanceof ApiError)) notifyError((err as Error).message)
    } finally {
      if (id === reqId.current) setLoading(false)
    }
  }

  // refreshFolder is the stale-hit background refresh: the replayed rows
  // stay on screen, one quiet request replaces them and the cache entry
  // behind them, and a failure only toasts — the replayed rows stand. It
  // never touches the loading flag, so the replay never blinks.
  async function refreshFolder(key: string, parentId: string, sid: string, id: number) {
    try {
      const page = await apiGet<SharePage>(
        `share/files?share_id=${encodeURIComponent(sid)}&parent_id=${encodeURIComponent(parentId)}`,
      )
      if (id !== reqId.current) return
      setItems(page.items ?? [])
      writeItems(key, page.items ?? [])
    } catch (err) {
      if (id !== reqId.current) return
      if (err instanceof ApiError && err.code === 'share_session_missing') {
        void open(passCode, { force: true })
        return
      }
      if (!(err instanceof ApiError)) notifyError((err as Error).message)
    }
  }

  // revalidate re-checks a protected share's server session behind the
  // cached view: the session lives about two hours, the cache a day, so a
  // revisit can paint rows on a session the server already dropped. Success
  // refreshes the root cache entry always, and the displayed meta and rows
  // only while the user stands where they were when it fired — a navigation
  // in between freezes the display, cache only. A pass-code answer reopens
  // the form; any other failure is swallowed: the view is cached data, and
  // an error toast about a check the user never asked for would be noise.
  async function revalidate(code: string) {
    const base = favoriteId
      ? `share?favorite_id=${favoriteId}`
      : `share?url=${encodeURIComponent(url ?? '')}`
    const suffix = !favoriteId && code ? `&pass_code=${encodeURIComponent(code)}` : ''
    const depth = stackRef.current.length
    try {
      const info = await apiGetQuiet<ShareInfo>(base + suffix)
      const name = info.title || fallbackTitle.current || t('share.fallback_title')
      const rootItems = info.items ?? []
      const skip = onlyFolderEntry(rootItems, info.next_page_token ?? '')
      writeDir<ShareCacheEntry>(shareDirKey(cacheSource, ''), {
        items: skip ? null : rootItems,
        token: info.next_page_token ?? '',
        shareId: info.share_id,
        title: name,
        owner: info.owner ?? '',
        protected: info.protected,
        rootSkipped: Boolean(skip),
        skipId: skip?.id,
        skipName: skip?.name,
      })
      if (stackRef.current.length !== depth) return
      setShareId(info.share_id)
      setTitle(name)
      setOwner(info.owner ?? '')
      callbacks.current.onState?.({ title: name, passCode: code, protected: info.protected, owner: info.owner ?? '' })
      callbacks.current.onTitle?.(name)
      if (skip) {
        // The root turned into a single folder while the user stood on it:
        // step through, exactly as a fresh open would.
        setItems(null)
        setStack([{ id: skip.id, name: skip.name }])
        setRootSkipped(true)
        void loadFolder(skip.id, info.share_id)
      } else {
        setItems(rootItems)
        setRootSkipped(false)
      }
    } catch (err) {
      const c = err instanceof ApiError ? err.code : ''
      if (c === 'pass_code_required' || c === 'pass_code_wrong') {
        setNeedPass(true)
        // The quiet read raises no toast of its own: a wrong remembered code
        // needs the reason spoken, while an expired session (required) just
        // reopens the form.
        if (c === 'pass_code_wrong') notifyError((err as Error).message)
      }
    }
  }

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

  // A double click on a video is 完整播放: restore a copy into Pack From
  // Shared (reusing one already there) and play that. 预览 stays the explicit
  // toolbar button.
  function openFile(f: FileItem) {
    if (isFolder(f)) enter(f)
    else void fullPlay(f)
  }

  // handToIINA opens the external player with the original link the server
  // supplied for 播放器 = IINA. Nothing is proxied through this app.
  function handToIINA(directURL: string) {
    window.location.href = iinaURL(directURL)
    notify(t('vfav.iina_hint'), 'info')
  }

  // preview plays the share's own stream: nothing is restored.
  async function preview(f: FileItem) {
    if (isFolder(f)) {
      enter(f)
      return
    }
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

  const shown = sortFiles(filterFiles(items ?? [], q, 'all'), sortKey, sortDir)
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
    if (isFolder(f)) return
    // The folder whose rows the badge belongs to: if the user navigates away
    // before the prepare job finishes, neither the paint nor the cache write
    // may follow them into another folder's listing.
    const dir = stack
    const rows = items ?? []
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
      // without another listing. The cache write stays put only while the
      // user has not navigated; the updater keeps the paint safe regardless.
      setItems((prev) => (prev ?? []).map((item) => (item.id === f.id ? { ...item, restored: true } : item)))
      if (stackRef.current === dir) {
        writeItems(dirKey(dir), rows.map((item) => (item.id === f.id ? { ...item, restored: true } : item)))
      }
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
        if (job.file_id) copies.push({ file_id: job.file_id, account_id: job.account_id ?? '' })
      }
      notify(await queueDownloads(copies, lang), 'info')
      clearSelection()
    } catch (err) {
      if (!(err instanceof ApiError)) notifyError(downloadErrorMessage(err, lang))
    } finally {
      setBusy('')
    }
  }

  // 收藏视频 saves the selected videos with the share's code, so a later
  // 完整播放 from 视频收藏夹 never asks for it again.
  async function addVideoFavorites(list: FileItem[]) {
    if (list.length === 0) return
    // Same as fullPlay: the badge belongs to the folder it was clicked in,
    // wherever the user is when the saves finish.
    const dir = stack
    const rows = items ?? []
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
      // star badge appears without a refresh, and write the marked rows back
      // to the cache while the user has not navigated away from them.
      const added = new Set(list.map((f) => f.id))
      setItems((prev) => (prev ?? []).map((f) => (added.has(f.id) ? { ...f, favorited: true } : f)))
      if (stackRef.current === dir) {
        writeItems(dirKey(dir), rows.map((f) => (added.has(f.id) ? { ...f, favorited: true } : f)))
      }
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
  // 预览 and 完整播放 act on one video at a time; a folder or a multi-select
  // leaves them disabled rather than guessing.
  const singleVideo = single && !isFolder(single) && isVideo(single) ? single : null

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
            <label className="fm-search">
              <SearchIcon />
              <input
                type="search"
                placeholder={t('share.filter_placeholder')}
                value={q}
                onChange={(e) => setQ(e.target.value)}
              />
            </label>
          </div>

          <div className="fm-actions">
            <button
              className="btn-icon"
              type="button"
              disabled={!singleVideo}
              onClick={() => singleVideo && void preview(singleVideo)}
            >
              <PlayIcon />
              {t('vfav.preview')}
            </button>
            <button
              className="btn-icon"
              type="button"
              disabled={!singleVideo || busy === 'prepare'}
              onClick={() => singleVideo && void fullPlay(singleVideo)}
              title={t('vfav.fullplay_title')}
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

          {items !== null && shown.length === 0 && !loading && (
            <p className="muted">{(items?.length ?? 0) === 0 ? t('share.empty') : t('files.no_match')}</p>
          )}

          <div className="file-body">
            {view === 'list' ? (
              <FileTable
                items={shown}
                selected={selected}
                onSelect={select}
                onOpen={openFile}
                badge={(f) => shareBadge(f, t)}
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
              />
            )}
          </div>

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
    </section>
  )
}
