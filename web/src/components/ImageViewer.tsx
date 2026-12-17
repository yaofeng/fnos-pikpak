import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { ApiError, apiGet, apiGetQuiet, basePath } from '../api'
import { isDesktop } from '../desktop'
import type { FileItem } from '../files'
import { getLang, makeT } from '../i18n'
import { imageSourcePath, normalizeImageURLs, type ImageURLPayload, type ImageURLs } from '../imageSource'
import { imageWindow } from '../shareSearch'
import { notifyError } from '../toast'
import { CloseIcon, DownloadIcon } from './icons'

// cacheKey names one picture by source and account: a share id pins the
// share's session, a drive file spends its row's own account. Two accounts
// may serve the same file id, so the id alone is not unique.
function cacheKey(f: FileItem, shareId?: string, accountOf?: (f: FileItem) => string | undefined): string {
  return shareId ? `share:${shareId}|${f.id}` : `drive:${accountOf?.(f) ?? ''}|${f.id}`
}

// ImageViewer is the image overlay for share files and drive files. It cycles
// through the images among the rows the caller displays (a folder's rows, or
// the search hits), fetching each one's signed URLs through share/file or the
// drive play route and caching them by source + account + file id so stepping
// back is instant. Arrow keys and the side buttons wrap at both ends; Escape
// or a click on the dark backdrop closes it. Clicks on the header or the
// picture itself do not.
export default function ImageViewer({
  shareId,
  accountOf,
  items,
  startId,
  onClose,
  onSessionMissing,
}: {
  shareId?: string
  // accountOf names the account that served a drive row; share rows ignore it.
  accountOf?: (f: FileItem) => string | undefined
  items: FileItem[]
  startId: string
  onClose: () => void
  // Search results have no open share behind them, so a lost pass-code
  // session can be reseeded and the fetch retried once. The share browser
  // leaves this out: its session is what opened the browser.
  onSessionMissing?: () => Promise<void>
}) {
  const t = makeT(getLang())
  // The current row is held by id, not position: rows may refresh underneath
  // and the id keeps pointing at the same picture.
  const images = useMemo(() => imageWindow(items, startId).items, [items, startId])
  const [currentId, setCurrentId] = useState(startId)
  const index = images.findIndex((f) => f.id === currentId)
  const file = index >= 0 ? images[index] : null

  // Loaded URLs and failures live in state so the picture paints as soon as
  // its fetch settles; inflight keeps a neighbour prefetch and a fast arrow
  // press from firing the same request twice.
  const [urls, setUrls] = useState<Record<string, ImageURLs>>({})
  const [failures, setFailures] = useState<Record<string, true>>({})
  const inflight = useRef(new Set<string>())
  // brokenId records a stream that answered but failed to decode; stepping
  // away and back retries the <img>.
  const [brokenId, setBrokenId] = useState<string | null>(null)

  const key = file ? cacheKey(file, shareId, accountOf) : ''
  const info = file ? urls[key] : undefined
  const failed = Boolean(file && (failures[key] || brokenId === key))

  const load = useCallback(
    (f: FileItem): Promise<void> => {
      const at = cacheKey(f, shareId, accountOf)
      if (urls[at] || failures[at] || inflight.current.has(at)) return Promise.resolve()
      inflight.current.add(at)
      const path = imageSourcePath({ shareId, account: accountOf?.(f) }, f.id)
      // A caller that can reseed the session gets a quiet first attempt, so
      // the expected miss raises no toast; every other caller keeps the api
      // layer's own reporting.
      const first = onSessionMissing ? apiGetQuiet<ImageURLPayload>(path) : apiGet<ImageURLPayload>(path)
      return first
        .then((got) => {
          setUrls((prev) => ({ ...prev, [at]: normalizeImageURLs(got) }))
        })
        .catch(async (err) => {
          if (onSessionMissing && err instanceof ApiError && err.code === 'share_session_missing') {
            try {
              await onSessionMissing()
              const got = await apiGet<ImageURLPayload>(path)
              setUrls((prev) => ({ ...prev, [at]: normalizeImageURLs(got) }))
              return
            } catch {
              // The reseed or the retry already raised its own toast.
            }
          } else if (onSessionMissing && err instanceof ApiError) {
            // The quiet first attempt suppressed its toast; report it here.
            notifyError(err.message, err.detail)
          } else if (onSessionMissing && !(err instanceof ApiError)) {
            notifyError((err as Error).message)
          }
          // The overlay shows its own line and stays open so the arrows keep
          // working.
          setFailures((prev) => ({ ...prev, [at]: true }))
        })
        .finally(() => {
          inflight.current.delete(at)
        })
    },
    [shareId, accountOf, urls, failures, onSessionMissing],
  )

  // The neighbours in arrow order, wrapping at both ends.
  const neighborFiles = useMemo(() => {
    if (index < 0 || images.length < 2) return []
    const n = images.length
    return [images[(index + 1) % n], images[(index - 1 + n) % n]].filter((f) => f.id !== currentId)
  }, [images, index, currentId])

  // Load the current image, then its live neighbours: stepping either way is
  // then instant, and the neighbour rule matches the arrows' wraparound.
  useEffect(() => {
    if (!file) return
    void load(file).then(() => {
      for (const n of neighborFiles) void load(n)
    })
  }, [index, currentId, file, neighborFiles, load])

  const step = useCallback(
    (delta: number) => {
      if (images.length === 0) return
      // A decode failure is remembered per picture only while it is current:
      // stepping away and back renders the <img> again instead of keeping a
      // stale error.
      setBrokenId(null)
      setCurrentId((id) => {
        const at = images.findIndex((f) => f.id === id)
        if (at < 0) return images[0].id
        return images[(at + delta + images.length) % images.length].id
      })
    },
    [images],
  )

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose()
      else if (e.key === 'ArrowLeft') step(-1)
      else if (e.key === 'ArrowRight') step(1)
    }
    document.addEventListener('keydown', onKey)
    return () => document.removeEventListener('keydown', onKey)
  }, [onClose, step])

  return (
    <div className="modal-backdrop image-viewer" onClick={onClose}>
      <header className="image-viewer-head" onClick={(e) => e.stopPropagation()}>
        <strong className="image-viewer-title" title={file?.name}>
          {file?.name ?? ''}
        </strong>
        {file && (
          <span className="image-viewer-count">
            {index + 1} / {images.length}
          </span>
        )}
        {!isDesktop() &&
          (info ? (
            <a
              className="icon-btn"
              href={`${basePath}${info.download_url}`}
              download={info.name}
              title={t('imageviewer.download')}
              aria-label={t('imageviewer.download')}
            >
              <DownloadIcon />
            </a>
          ) : (
            <button
              type="button"
              className="icon-btn"
              disabled
              title={t('imageviewer.download')}
              aria-label={t('imageviewer.download')}
            >
              <DownloadIcon />
            </button>
          ))}
        <button
          type="button"
          className="icon-btn"
          onClick={onClose}
          title={t('imageviewer.close')}
          aria-label={t('imageviewer.close')}
        >
          <CloseIcon />
        </button>
      </header>

      <div className="image-viewer-stage">
        {images.length > 1 && (
          <button
            type="button"
            className="image-viewer-arrow prev"
            onClick={(e) => {
              e.stopPropagation()
              step(-1)
            }}
            title={t('imageviewer.prev')}
            aria-label={t('imageviewer.prev')}
          >
            ‹
          </button>
        )}

        {file && info && !failed && (
          <img
            className="image-viewer-img"
            src={`${basePath}${info.stream_url}`}
            alt={file.name}
            onClick={(e) => e.stopPropagation()}
            onError={() => setBrokenId(key)}
          />
        )}
        {file && !info && !failed && <p className="muted">{t('player.loading')}</p>}
        {failed && <p className="muted">{t('imageviewer.failed')}</p>}
        {!file && <p className="muted">{t('imageviewer.failed')}</p>}

        {images.length > 1 && (
          <button
            type="button"
            className="image-viewer-arrow next"
            onClick={(e) => {
              e.stopPropagation()
              step(1)
            }}
            title={t('imageviewer.next')}
            aria-label={t('imageviewer.next')}
          >
            ›
          </button>
        )}
      </div>
    </div>
  )
}
