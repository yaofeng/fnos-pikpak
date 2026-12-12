import { cacheStatusView, type CacheStatusView } from '../cacheStatusView'
import { getLang, makeT } from '../i18n'
import type { CacheStatusItem } from '../settings'

// The tone of the first line: an ordinary state is muted, a failure is an
// error and an interrupted pass is a warning.
const TONE_CLASS: Record<CacheStatusView['tone'], string> = {
  muted: 'muted',
  error: 'cache-error',
  warn: 'cache-partial',
}

// CacheStatusCell draws the 状态 column of the cache manager. The column has a
// fixed width (see .cache-status-col): the first line is the status, and a
// running crawl adds its counters on a second line, so a poll that only moves
// progress cannot resize the column or reflow the table. Both lines are capped
// with an ellipsis and carry the full text as a native title tooltip.
export default function CacheStatusCell({ item }: { item: CacheStatusItem }) {
  const view = cacheStatusView(item, makeT(getLang()))
  return (
    <td className="small cache-status-col">
      <div className={`cache-status-line ${TONE_CLASS[view.tone]}`} title={view.status}>
        {view.status}
      </div>
      {view.detail ? (
        <div className="cache-status-line muted small" title={view.detail}>
          {view.detail}
        </div>
      ) : null}
    </td>
  )
}