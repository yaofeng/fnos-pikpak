// Client helpers for GET /api/logs. They are kept free of React so the query
// rules (request-id mode, keyset paging, de-duplication) can be unit tested.

export type LogEntry = {
  id: number
  ts: string
  ts_ms: number
  level: string
  msg: string
  request_id: string
  fields?: Record<string, unknown>
}

export type LogPage = {
  items: LogEntry[]
  next_before_id?: number
}

export type LogFilters = {
  level?: string
  q?: string
  request_id?: string
  task_id?: string
}

export const logPageSize = 100

// traceTaskFilters switches an active request trace to a task filter: the old
// request_id must be cleared from both the form and the query, otherwise the
// task button appears to work only until the next Search.
export function traceTaskFilters(filters: LogFilters, taskId: string): LogFilters {
  return { ...filters, request_id: '', task_id: taskId.trim() }
}

export function buildLogsQuery(filters: LogFilters, beforeId?: number, limit = logPageSize): string {
  const params = new URLSearchParams()
  params.set('limit', String(limit))
  const requestId = filters.request_id?.trim() ?? ''
  for (const key of ['level', 'q', 'request_id', 'task_id'] as const) {
    const value = filters[key]?.trim() ?? ''
    if (value) params.set(key, value)
  }
  // A request timeline is read oldest-first to tell the story in order, and the
  // server switches to ascending order for request_id; keyset paging with
  // before_id only applies to the reverse-chronological list.
  if (!requestId && beforeId && beforeId > 0) params.set('before_id', String(beforeId))
  return `logs?${params.toString()}`
}

// appendLogPage merges a page loaded with before_id into the rows already on
// screen. Rows are de-duplicated by id so a refresh racing with a load-more
// cannot show the same entry twice.
export function appendLogPage(current: LogEntry[], page: LogPage, replace = false): LogEntry[] {
  if (replace) return page.items
  const seen = new Set(current.map((entry) => entry.id))
  const merged = current.slice()
  for (const entry of page.items) {
    if (seen.has(entry.id)) continue
    seen.add(entry.id)
    merged.push(entry)
  }
  return merged
}
