import { useEffect, useRef, useState } from 'react'
import { ApiError, apiGet, basePath } from '../api'
import { isDesktop } from '../desktop'
import { getLang, makeT } from '../i18n'
import { formatClock, guessMime, playPath } from '../player'
import { reopenKey, shouldSkipReopen } from '../reopen'
import { notifyError } from '../toast'

export type PlayInfo = {
  file_id: string
  name: string
  mime: string
  size: number
  stream_url: string
}

const rates = [0.5, 1, 1.25, 1.5, 2]

export default function Player({
  fileId,
  name,
  onClose,
  infoPath,
  streamURL,
  initialInfo,
  account,
}: {
  fileId: string
  name: string
  onClose: () => void
  // infoPath overrides where the stream info comes from, so a file inside a
  // share can play through the same player.
  infoPath?: string
  // streamURL plays a URL the caller already signed (完整播放), skipping the
  // info request entirely.
  streamURL?: string
  // initialInfo is play info the caller already fetched (自有文件播放入口),
  // so the mime and stream_url come from the server without a second request.
  initialInfo?: PlayInfo
  // account scopes the default info route to one bound account. Shares pass
  // infoPath instead, so they simply leave it out.
  account?: string
}) {
  const t = makeT(getLang())
  const [info, setInfo] = useState<PlayInfo | null>(initialInfo ?? null)
  // Set when the info fetch failed: the placeholder below must not keep
  // claiming a load that already died — the toast carries the failure.
  const [failed, setFailed] = useState(false)
  const [rate, setRate] = useState(1)
  const [unsupported, setUnsupported] = useState(false)
  const [time, setTime] = useState(0)
  const [duration, setDuration] = useState(0)
  const videoRef = useRef<HTMLVideoElement | null>(null)
  const shellRef = useRef<HTMLDivElement | null>(null)

  // An Activity re-show reruns this effect with the same file: a settled
  // load is remembered by key, so returning to a hidden tab neither resets
  // info nor refetches — the video element keeps its DOM and src through
  // hidden mode and resumes at its position. The key records at settle, not
  // at start, and an unsettled run clears it in cleanup: a fetch torn down
  // mid-flight (StrictMode's dev re-invoke, hiding the tab while loading)
  // must retry on the next run instead of being remembered as done. A
  // genuinely different file (or a fresh mount, which resets the ref) loads
  // as before.
  const loadedKey = useRef<string | null>(null)
  useEffect(() => {
    const depsKey = reopenKey([fileId, infoPath, streamURL, account, name])
    if (initialInfo) {
      loadedKey.current = depsKey
      setFailed(false)
      setInfo(initialInfo)
      return
    }
    if (shouldSkipReopen(loadedKey.current, depsKey)) return
    let alive = true
    setInfo(null)
    setFailed(false)
    if (streamURL) {
      // A signed URL needs no fetch: the load settles right here.
      loadedKey.current = depsKey
      setInfo({ file_id: fileId, name, mime: '', size: 0, stream_url: streamURL })
      return () => {
        alive = false
      }
    }
    apiGet<PlayInfo>(infoPath ?? playPath(fileId, account))
      .then((got) => {
        if (alive) {
          loadedKey.current = depsKey
          setInfo(got)
        }
      })
      .catch((e: Error) => {
        if (alive) {
          loadedKey.current = depsKey
          setFailed(true)
          // The api layer already reported the ApiError itself; re-reporting
          // it here would double-count the failure in the history.
          if (!(e instanceof ApiError)) notifyError(e.message)
        }
      })
    return () => {
      alive = false
      // Settled runs keep their key (the re-show skip depends on it);
      // unsettled ones forget it so the next run retries the fetch.
      if (loadedKey.current !== depsKey) loadedKey.current = null
    }
  }, [fileId, infoPath, streamURL, name, account, initialInfo])

  const mime = info ? guessMime(info.name, info.mime) : ''
  const src = info ? `${basePath}${info.stream_url}` : ''

  // No transcoding in v1: if the browser cannot decode the file, say so and
  // point at the download instead of spinning forever.
  useEffect(() => {
    const v = videoRef.current
    if (!v || !info) return
    setUnsupported(v.canPlayType(mime) === '')
  }, [info, mime])

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        if (document.fullscreenElement) void document.exitFullscreen()
        else onClose()
      }
    }
    document.addEventListener('keydown', onKey)
    return () => document.removeEventListener('keydown', onKey)
  }, [onClose])

  function changeRate(r: number) {
    setRate(r)
    if (videoRef.current) videoRef.current.playbackRate = r
  }

  function toggleFullscreen() {
    if (document.fullscreenElement) {
      void document.exitFullscreen()
      return
    }
    void shellRef.current?.requestFullscreen()
  }

  return (
    <div className="modal-backdrop player-backdrop" onClick={onClose}>
      <div className="player" onClick={(e) => e.stopPropagation()} ref={shellRef}>
        <header className="player-head">
          <strong className="player-title" title={info?.name || name}>
            {info?.name || name}
          </strong>
          <div className="player-actions">
            {rates.map((r) => (
              <button key={r} type="button" className={rate === r ? 'active' : ''} onClick={() => changeRate(r)}>
                {r}×
              </button>
            ))}
            <button type="button" onClick={toggleFullscreen}>
{t('player.fullscreen')}
            </button>
            {src && !isDesktop() && (
              <a className="button" href={src} download={info?.name || name}>
{t('common.download')}
              </a>
            )}
            <button type="button" onClick={onClose}>
{t('common.close')}
            </button>
          </div>
        </header>

        {!info && !failed && <p className="muted">{t('player.loading')}</p>}
        {unsupported && (
          <p className="notice">{t('player.unsupported').replace('{mime}', mime)}</p>
        )}

        {src && (
          <video
            ref={videoRef}
            className="player-video"
            src={src}
            controls
            autoPlay
            playsInline
            onTimeUpdate={(e) => setTime(e.currentTarget.currentTime)}
            onLoadedMetadata={(e) => setDuration(e.currentTarget.duration || 0)}
            onError={() => setUnsupported(true)}
          />
        )}

        <footer className="player-foot muted small">
          <span>
            {formatClock(time)} / {formatClock(duration)}
          </span>
          {info && <span>{mime}</span>}
        </footer>
      </div>
    </div>
  )
}
