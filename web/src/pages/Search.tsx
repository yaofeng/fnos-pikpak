import { Activity, useCallback, useEffect, useRef, useState, type FormEvent } from 'react'
import { Link } from 'react-router-dom'
import { apiGet, apiPost, ApiError } from '../api'
import { copyText } from '../clipboard'
import ShareBrowser, { type ShareState } from '../components/ShareBrowser'
import { EyeIcon, GlobeIcon, SearchIcon, ShareIcon } from '../components/icons'
import {
  appendResults,
  hasMorePages,
  highlightTerms,
  shareCount,
  shareURL,
  type WebResult,
  type WebSearchPage,
} from '../search'
import { getLang, makeT } from '../i18n'
import { notifyError } from '../toast'
import { afterClose, openTab, type WebTab } from '../webTabs'

// The provider serves ten pages, each one a paid query.
const maxPage = 10

// Search is 全网搜索: a search-engine query limited to the PikPak site. The
// person types only the keyword — the server adds the site: filter. A result
// opens in an in-app tab (its page is rendered on mypikpak.com), and a
// right-click on a tab can copy its address. Results append as the list is
// scrolled: there is no pager, and a short page keeps loading until the
// window is filled or the keyword runs out.
export default function Search() {
  const t = makeT(getLang())
  const [q, setQ] = useState('')
  const [items, setItems] = useState<WebResult[] | null>(null)
  const [query, setQuery] = useState('')
  const [page, setPage] = useState(1)
  const [hasMore, setHasMore] = useState(false)
  // What the provider returned for the first page and how many of those were
  // share pages: shown when most of a page was dropped for not being a share.
  const [firstRaw, setFirstRaw] = useState(0)
  const [firstKept, setFirstKept] = useState(0)
  // 'share' lists only pages the app can open; 'all' also lists the site's
  // other pages, and the share pages are marked with an icon.
  const [scope, setScope] = useState<'share' | 'all'>('share')
  const [firstShares, setFirstShares] = useState(0)
  const [loading, setLoading] = useState(false)
  const [loadingMore, setLoadingMore] = useState(false)
  // The wrapped result whose destination is being asked for right now.
  const [resolving, setResolving] = useState('')
  const [needKey, setNeedKey] = useState(false)
  // Whether the form has reached the top of the result list and is pinned
  // there; only then does it carry the shadow that separates it from the
  // results scrolling beneath it.
  const pageRef = useRef<HTMLElement | null>(null)
  const pinMark = useRef<HTMLDivElement | null>(null)
  const [pinned, setPinned] = useState(false)

  const [tabs, setTabs] = useState<WebTab[]>([])
  const [activeId, setActiveId] = useState<number | null>(null)
  // The preview tab to re-enter from the results page: the one last viewed.
  // It is remembered while the results are showing, when the tab bar is gone.
  const [lastTabId, setLastTabId] = useState<number | null>(null)
  const [tabMenu, setTabMenu] = useState<{ x: number; y: number; tab: WebTab } | null>(null)
  const [copied, setCopied] = useState(false)
  const [tabNote, setTabNote] = useState('')
  // What each share tab learned while it was open: the title it settled on and
  // the pass code that worked, so 加入收藏 can save the same thing.
  const [tabStates, setTabStates] = useState<Record<number, ShareState>>({})
  const nextTabId = useRef(1)
  const active = tabs.find((t) => t.id === activeId) ?? null
  const enterTab = tabs.find((t) => t.id === lastTabId) ?? tabs[tabs.length - 1] ?? null

  // A context menu closes on the next click anywhere, like the file menu.
  useEffect(() => {
    if (!tabMenu) return
    const close = () => setTabMenu(null)
    window.addEventListener('click', close)
    return () => window.removeEventListener('click', close)
  }, [tabMenu])

  // "已复制地址" is a receipt, not a state: it clears itself.
  useEffect(() => {
    if (!copied) return
    const timer = window.setTimeout(() => setCopied(false), 2000)
    return () => window.clearTimeout(timer)
  }, [copied])

  useEffect(() => {
    if (!tabNote) return
    const timer = window.setTimeout(() => setTabNote(''), 2500)
    return () => window.clearTimeout(timer)
  }, [tabNote])

  // The search box pins once its place scrolls above the result list. A
  // one-pixel mark just before the form leaves the scrollport at the same
  // moment the form starts sticking; hiding the engine's Activity makes the
  // mark report out of view and re-measures when it returns.
  useEffect(() => {
    const root = pageRef.current
    const mark = pinMark.current
    if (!root || !mark) return
    const observer = new IntersectionObserver(
      (entries) => setPinned(!entries.some((entry) => entry.isIntersecting)),
      { root },
    )
    observer.observe(mark)
    return () => observer.disconnect()
  }, [])

  async function run(e?: FormEvent) {
    e?.preventDefault()
    const keyword = q.trim()
    if (!keyword) return
    setLoading(true)
    setNeedKey(false)
    setHasMore(false)
    try {
      const body = await apiGet<WebSearchPage>(
        `web-search?q=${encodeURIComponent(keyword)}&page=1`,
      )
      const got = body.items ?? []
      setItems(got)
      setQuery(body.query ?? keyword)
      setPage(1)
      setHasMore(hasMorePages(1, got.length, maxPage))
      setFirstRaw(body.raw ?? 0)
      setFirstKept(got.length)
      setScope(body.scope === 'all' ? 'all' : 'share')
      setFirstShares(shareCount(got))
    } catch (err) {
      // A missing or rejected provider key is a setup step, not a failed
      // search: point at 参数设置 instead of shouting in red. Any other
      // failure is already toasted by the api layer, so nothing to do here.
      const code = err instanceof ApiError ? err.code : ''
      if (code === 'search_key_missing' || code === 'search_key_rejected') {
        setNeedKey(true)
      }
      setItems(null)
    } finally {
      setLoading(false)
    }
  }

  // The next page appends to the list already on screen. It is one more paid
  // query, so nothing asks for it until the list is scrolled near its end (or
  // the window still has room after a short page).
  const loadMore = useCallback(async () => {
    if (loading || loadingMore || !hasMore || items === null) return
    setLoadingMore(true)
    const next = page + 1
    try {
      const body = await apiGet<WebSearchPage>(
        `web-search?q=${encodeURIComponent(query)}&page=${next}`,
      )
      const got = body.items ?? []
      setItems((prev) => appendResults(prev ?? [], got))
      setPage(next)
      setHasMore(hasMorePages(next, got.length, maxPage))
    } catch {
      // Keep what is on screen; the person can search again. The api layer
      // has already toasted the failure.
      setHasMore(false)
    } finally {
      setLoadingMore(false)
    }
  }, [hasMore, items, loading, loadingMore, page, query])

  // The sentinel sits after the last result. Re-observing whenever the list
  // grows means a page too short to fill the window loads the next one at
  // once, instead of waiting for a scroll that cannot happen.
  const sentinel = useRef<HTMLDivElement | null>(null)
  const loadMoreRef = useRef(loadMore)
  useEffect(() => {
    loadMoreRef.current = loadMore
  }, [loadMore])
  useEffect(() => {
    const node = sentinel.current
    if (!node || !hasMore || loading || loadingMore) return
    const observer = new IntersectionObserver(
      (entries) => {
        if (entries.some((entry) => entry.isIntersecting)) void loadMoreRef.current()
      },
      { rootMargin: '300px 0px' },
    )
    observer.observe(node)
    return () => observer.disconnect()
  }, [hasMore, loading, loadingMore, items?.length])

  function openResult(hit: WebResult) {
    const got = openTab(tabs, { id: nextTabId.current++, title: hit.title, url: hit.url })
    setTabs(got.tabs)
    setActiveId(got.id)
    setLastTabId(got.id)
  }

  // A wrapped result is one of the search provider's click redirects: its
  // address is asked for now, when it is opened, and not while the list was
  // built. A share continues in an in-app tab like any other share; anything
  // else goes to the browser. When it cannot be read the wrapper itself still
  // opens: it is a redirect, so the browser lands on the same page.
  async function followResult(hit: WebResult) {
    if (!hit.wrapped) {
      if (hit.share) openResult(hit)
      else openExternal(hit.url)
      return
    }
    setResolving(hit.url)
    try {
      const body = await apiGet<{ url: string }>(
        `web-search/resolve?url=${encodeURIComponent(hit.url)}`,
      )
      const dest = body.url
      const share = shareURL(dest) !== ''
      // The answer is kept, so opening it again does not ask twice.
      setItems(
        (prev) =>
          prev &&
          prev.map((r) => (r.url === hit.url ? { ...r, url: dest, wrapped: false, share } : r)),
      )
      if (share) openResult({ ...hit, url: dest })
      else openExternal(dest)
    } catch {
      openExternal(hit.url)
    } finally {
      setResolving('')
    }
  }

  // A new tab, opened by the person's own click so the browser allows it.
  function openExternal(url: string) {
    const a = document.createElement('a')
    a.href = url
    a.target = '_blank'
    a.rel = 'noopener noreferrer'
    a.click()
  }

  function closeTab(id: number) {
    const next = afterClose(tabs, id, activeId)
    setActiveId(next)
    setLastTabId((prev) => {
      if (prev !== id) return prev
      return next ?? tabs.filter((t) => t.id !== id).at(-1)?.id ?? null
    })
    setTabs(tabs.filter((t) => t.id !== id))
    setTabStates((prev) => {
      const next = { ...prev }
      delete next[id]
      return next
    })
  }

  function noteTabTitle(id: number, title: string) {
    setTabs((prev) => prev.map((t) => (t.id === id ? { ...t, title } : t)))
  }

  async function addFavorite(tab: WebTab) {
    setTabMenu(null)
    const state = tabStates[tab.id]
    try {
      await apiPost('share-favorites', {
        url: tab.url,
        title: state?.title ?? tab.title,
        pass_code: state?.passCode ?? '',
      })
      setTabNote(t('search.added_favorite'))
    } catch {
      // The api layer has already toasted the failure.
    }
  }

  async function copyTabAddress(tab: WebTab) {
    setTabMenu(null)
    if (await copyText(tab.url)) {
      setCopied(true)
    } else {
      notifyError(t('search.copy_failed'))
    }
  }

  const searched = items !== null && !loading

  return (
    <section ref={pageRef} className={active ? 'search-page viewer' : 'search-page'}>
      {!active && enterTab && (
        <div className="se-preview-anchor">
          <button
            type="button"
            className="icon-btn se-enter-preview"
            title={t('search.enter_preview')}
            aria-label={t('search.enter_preview')}
            onClick={() => setActiveId(enterTab.id)}
          >
            <EyeIcon size={17} />
          </button>
        </div>
      )}
      {tabs.length > 0 && active && (
        <div className="wtabs" role="tablist" aria-label={t('search.tabs_label')}>
          <button
            type="button"
            className="wtab wtab-back"
            title={t('search.back_to_results')}
            aria-label={t('search.back_to_results')}
            onClick={() => setActiveId(null)}
          >
            <GlobeIcon size={18} />
          </button>
          {tabs.map((tab) => (
            <div
              key={tab.id}
              role="tab"
              aria-selected={tab.id === activeId}
              className={tab.id === activeId ? 'wtab active' : 'wtab'}
              title={tab.title}
              onClick={() => {
                setActiveId(tab.id)
                setLastTabId(tab.id)
              }}
              onContextMenu={(e) => {
                e.preventDefault()
                setTabMenu({ x: e.clientX, y: e.clientY, tab })
              }}
            >
              <span className="wtab-title">{tab.title}</span>
              <button
                type="button"
                className="wtab-close"
                aria-label={t('search.close_tab')}
                onClick={(e) => {
                  e.stopPropagation()
                  closeTab(tab.id)
                }}
              >
                ×
              </button>
            </div>
          ))}
          {(copied || tabNote) && <span className="wtab-note">{tabNote || t('search.address_copied')}</span>}
        </div>
      )}

      {/* Every arm lives in an Activity, like the kept-alive pages in App:
          the engine and each open tab keep their state and DOM while hidden,
          so switching tabs never remounts or refetches. Hidden Activities
          tear effects down, so children re-run them on re-show —
          ShareBrowser's open guard turns those re-runs into no-ops. Closing
          a tab removes its Activity outright: unmount is the destroy. */}
      <Activity mode={active ? 'hidden' : 'visible'}>
        <div className={searched ? 'search-engine has-results' : 'search-engine'}>
          <div className="se-col">
            <h1 className="se-logo">
              PikPak <span>{t('search.logo')}</span>
            </h1>
          </div>
          {/* Only the search row pins. The form is full-width so its white
              band and bottom edge run across the page like Google's results
              header; the content column inside keeps the field aligned with
              the results. */}
          <div ref={pinMark} className="se-pin-mark" aria-hidden="true" />
          <form className={pinned ? 'se-logo-form pinned' : 'se-logo-form'} onSubmit={(e) => void run(e)}>
            <div className="se-col">
              <div className="se-field">
              <SearchIcon size={18} />
              <input
                type="search"
                value={q}
                placeholder={t('search.placeholder')}
                onChange={(e) => setQ(e.target.value)}
                aria-label={t('search.keyword_label')}
              />
              <button type="submit" disabled={loading || !q.trim()}>
                {loading ? t('search.searching') : t('search.search')}
              </button>
              </div>
            </div>
          </form>

          <div className="se-col">
            {needKey && (
              <p className="se-count">
                {t('search.need_key_a')} <Link to="/settings">{t('settings.title')}</Link> {t('search.need_key_b')}
              </p>
            )}

            {searched && items.length > 0 && (
              <p className="se-count">{t('search.loaded_count').replace('{n}', String(items.length))}</p>
            )}
            {searched && scope === 'share' && firstKept > 0 && firstRaw > firstKept && (
              <p className="se-count">
                {t('search.dropped_hint')
                  .replace('{raw}', String(firstRaw))
                  .replace('{kept}', String(firstKept))}
              </p>
            )}
            {searched && scope === 'all' && (
              <p className="se-count">
                {t('search.all_hint')
                  .replace('{raw}', String(firstRaw))
                  .replace('{shares}', String(firstShares))}
              </p>
            )}
            {searched && items.length === 0 && page === 1 && (
              <p className="se-count">
                {t('search.no_results').replace('{query}', query)}
              </p>
            )}

            {searched && items.length > 0 && (
              <ol className="se-results">
                {items.map((hit) => (
                  <li key={hit.url}>
                    <div className="se-title-row">
                      <a
                        className="se-title"
                        href={hit.url}
                        title={hit.title}
                        aria-busy={resolving === hit.url}
                        onClick={(e) => {
                          // Modified clicks keep the browser's own behavior; a
                          // plain click on a share stays in the app, and a
                          // wrapped result is resolved before it is opened.
                          if (e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0) return
                          if (!hit.share && !hit.wrapped) return
                          e.preventDefault()
                          void followResult(hit)
                        }}
                      >
                        {hit.title}
                      </a>
                      {scope === 'all' && hit.share && (
                        <span className="se-share" title={t('search.share_badge')}>
                          <ShareIcon size={13} />
                        </span>
                      )}
                    </div>
                    {hit.snippet && (
                      <p className="se-snippet">
                        {highlightTerms(hit.snippet, query).map((part, i) =>
                          part.hit ? (
                            <mark key={i} className="se-hl">
                              {part.text}
                            </mark>
                          ) : (
                            <span key={i}>{part.text}</span>
                          ),
                        )}
                      </p>
                    )}
                  </li>
                ))}
              </ol>
            )}

            {searched && items.length > 0 && (
              <div className="se-more" ref={sentinel} aria-live="polite">
                {loadingMore ? t('search.loading_more') : hasMore ? '' : t('search.no_more')}
              </div>
            )}
          </div>
        </div>
      </Activity>
      {tabs.map((tab) => (
        <Activity key={tab.id} mode={tab.id === activeId ? 'visible' : 'hidden'}>
          <ShareBrowser
            url={tab.url}
            initialTitle={tab.title}
            initialPassCode={tabStates[tab.id]?.passCode}
            onTitle={(title) => noteTabTitle(tab.id, title)}
            onState={(state) => setTabStates((prev) => ({ ...prev, [tab.id]: state }))}
          />
        </Activity>
      ))}

      {tabMenu && (
        <div className="context-menu" style={{ left: tabMenu.x, top: tabMenu.y }}>
          <button type="button" onClick={() => void copyTabAddress(tabMenu.tab)}>
            {t('search.copy_address')}
          </button>
          <button type="button" onClick={() => void addFavorite(tabMenu.tab)}>
            {t('search.add_favorite')}
          </button>
          <button
            type="button"
            className="danger"
            onClick={() => {
              closeTab(tabMenu.tab.id)
              setTabMenu(null)
            }}
          >
            {t('search.close_tab')}
          </button>
        </div>
      )}
    </section>
  )
}
