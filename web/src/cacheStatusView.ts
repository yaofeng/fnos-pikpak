import { dateText } from './dates'
import { cacheStatusKey, type CacheStatusItem } from './settings'

// CacheStatusView is one row's 状态 cell the way the cache table draws it:
// status always owns the first line, detail is the second line that only a
// running crawl (or a scheduled retry) fills in. Both are plain strings so the
// cell can cap them to the column, ellipsise and expose the full text as a
// native title tooltip.
export type CacheStatusView = {
  status: string
  detail: string
  tone: 'muted' | 'error' | 'warn'
}

// cacheStatusView renders one share's status. While a crawl runs, the single
// translated indexing sentence ("正在索引：N 个目录，M 个条目") is split at its
// separator so the counters that move on every poll sit on their own line.
// A translation without a separator stays on one line rather than losing text.
export function cacheStatusView(
  item: CacheStatusItem,
  t: (key: string) => string,
): CacheStatusView {
  const key = cacheStatusKey(item)
  switch (key) {
    case 'cache.indexing': {
      const text = t('cache.indexing')
        .replace('{folders}', String(item.folders_done))
        .replace('{entries}', String(item.entries_done))
      const at = text.search(/[:：]/)
      if (at < 0) return { status: text, detail: '', tone: 'muted' }
      return {
        status: text.slice(0, at).trim(),
        detail: text.slice(at + 1).trim(),
        tone: 'muted',
      }
    }
    case 'cache.status_error':
      return {
        status: t('cache.status_error').replace('{error}', item.error),
        detail: item.next_retry_at
          ? t('cache.retry_at').replace('{time}', dateText(item.next_retry_at))
          : '',
        tone: 'error',
      }
    case 'cache.status_partial':
      return { status: t('cache.status_partial'), detail: '', tone: 'warn' }
    default:
      return { status: t(key), detail: '', tone: 'muted' }
  }
}