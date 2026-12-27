import { useEffect, useRef, useState } from 'react'
import { ApiError, apiGet } from '../api'
import { getLang, makeT } from '../i18n'
import { openInIINA } from '../iina'
import { playPath } from '../player'
import { notify, notifyError } from '../toast'
import Player, { type PlayInfo } from './Player'

type DrivePlayInfo = PlayInfo & { direct_url?: string }

// DrivePlayer is the playback entry for files the user owns (我的文件 and
// 回收站). It asks the server for the play info first: when 设置 → 播放器 =
// IINA the response carries the file's own signed CDN link (direct_url),
// which is handed to IINA and the in-app Player is never mounted. Otherwise
// the same response feeds the built-in Player, keeping the server's mime and
// stream_url without fetching play/{id} a second time.
export default function DrivePlayer({
  fileId,
  name,
  account,
  onClose,
}: {
  fileId: string
  name: string
  account?: string
  onClose: () => void
}) {
  const [info, setInfo] = useState<DrivePlayInfo | null>(null)
  // The parent passes an inline close callback; keeping it in a ref keeps a
  // parent re-render from re-running the fetch (and handing IINA twice).
  const onCloseRef = useRef(onClose)
  useEffect(() => {
    onCloseRef.current = onClose
  }, [onClose])

  useEffect(() => {
    let alive = true
    apiGet<DrivePlayInfo>(playPath(fileId, account))
      .then((got) => {
        if (!alive) return
        if (got.direct_url) {
          openInIINA(got.direct_url)
          notify(makeT(getLang())('vfav.iina_hint'), 'info')
          onCloseRef.current()
          return
        }
        setInfo(got)
      })
      .catch((e: Error) => {
        if (!alive) return
        // The api layer already reported the ApiError itself; re-reporting
        // it here would double-count the failure in the history.
        if (!(e instanceof ApiError)) notifyError(e.message)
        onCloseRef.current()
      })
    return () => {
      alive = false
    }
  }, [fileId, account])

  if (!info) {
    return (
      <div className="modal-backdrop player-backdrop" onClick={() => onCloseRef.current()}>
        <div className="player" onClick={(e) => e.stopPropagation()}>
          <p className="muted">{makeT(getLang())('player.loading')}</p>
        </div>
      </div>
    )
  }
  return <Player fileId={fileId} name={name} account={account} initialInfo={info} onClose={onClose} />
}
