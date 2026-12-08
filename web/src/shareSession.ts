// The server keeps each opened share's pass-code session in memory. A restart
// or an expired session makes share/file, share/restore and videos/prepare
// answer share_session_missing until the share is opened again. The search
// results in 分享收藏夹 have no open share behind them, so every share action
// there goes through these helpers.
import { ApiError, apiGet } from './api'
import { notifyError } from './toast'

// seedShareSession re-opens a saved share, which is all the server needs to
// hold the session again. A favourite supplies its sealed pass code and a
// fresh, complete root is answered from SQLite, so this is usually cheap.
export async function seedShareSession(shareId: string): Promise<void> {
  await apiGet(`share?share_id=${encodeURIComponent(shareId)}`)
}

// shareRequest runs one request that needs the share's session. The first
// attempt is quiet because a missing session is an expected state, not an
// error worth a toast: it is reseeded from the favourite and the request
// repeated once. Any other failure is reported here, since the quiet first
// attempt suppressed the api layer's own toast.
export async function shareRequest<T>(
  shareId: string,
  run: (quiet: boolean) => Promise<T>,
): Promise<T> {
  try {
    return await run(true)
  } catch (err) {
    if (err instanceof ApiError && err.code === 'share_session_missing') {
      await seedShareSession(shareId)
      return run(false)
    }
    if (err instanceof ApiError) notifyError(err.message, err.detail)
    else notifyError((err as Error).message)
    throw err
  }
}