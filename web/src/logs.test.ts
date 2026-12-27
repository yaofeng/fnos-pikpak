import { describe, expect, it } from 'vitest'
import { appendLogPage, buildLogsQuery, traceTaskFilters, type LogEntry } from './logs'

describe('buildLogsQuery', () => {
  it('drops blank filters and keeps the default limit', () => {
    expect(buildLogsQuery({ level: '', q: '  ', request_id: '', task_id: '' })).toBe('logs?limit=100')
  })

  it('encodes filters and keyset paging for the reverse-chronological list', () => {
    const query = buildLogsQuery({ level: 'ERROR', q: '转存 失败', task_id: 't1' }, 42)
    const params = new URLSearchParams(query.slice('logs?'.length))
    expect(params.get('level')).toBe('ERROR')
    expect(params.get('q')).toBe('转存 失败')
    expect(params.get('task_id')).toBe('t1')
    expect(params.get('before_id')).toBe('42')
    expect(params.has('request_id')).toBe(false)
  })

  it('drops before_id in request timeline mode so the ascending list starts at the top', () => {
    const query = buildLogsQuery({ request_id: 'req-abc' }, 42)
    const params = new URLSearchParams(query.slice('logs?'.length))
    expect(params.get('request_id')).toBe('req-abc')
    expect(params.has('before_id')).toBe(false)
  })
})

describe('appendLogPage', () => {
  const entry = (id: number): LogEntry => ({
    id,
    ts: '2026-12-27T00:00:00Z',
    ts_ms: id,
    level: 'INFO',
    msg: 'm',
    request_id: '',
  })

  it('appends older rows once and ignores duplicates', () => {
    const merged = appendLogPage([entry(3), entry(2)], { items: [entry(2), entry(1)] })
    expect(merged.map((e) => e.id)).toEqual([3, 2, 1])
  })

  it('replaces on a fresh query', () => {
    const merged = appendLogPage([entry(3)], { items: [entry(9)] }, true)
    expect(merged.map((e) => e.id)).toEqual([9])
  })
})

describe('traceTaskFilters', () => {
  it('clears the old request id and pins the task id while keeping other filters', () => {
    const next = traceTaskFilters(
      { level: 'WARN', q: '转存', request_id: 'req-old', task_id: '' },
      ' task-42 ',
    )
    expect(next).toEqual({ level: 'WARN', q: '转存', request_id: '', task_id: 'task-42' })
    expect(buildLogsQuery(next)).toBe('logs?limit=100&level=WARN&q=%E8%BD%AC%E5%AD%98&task_id=task-42')
  })
})
