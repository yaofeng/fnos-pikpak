import { renderToStaticMarkup } from 'react-dom/server'
import { beforeEach, describe, expect, test } from 'vitest'
import CacheStatusCell from './CacheStatusCell'
import { setLang } from '../i18n'
import type { CacheStatusItem } from '../settings'

function item(overrides: Partial<CacheStatusItem> = {}): CacheStatusItem {
  return {
    share_id: 'S1',
    favorited: true,
    share_title: '资料合集',
    owner: '',
    indexed_at: '',
    attempted_at: '',
    updated_at: '',
    status: 'never',
    dirs: 0,
    entries: 0,
    truncated: false,
    error: '',
    error_kind: '',
    next_retry_at: '',
    crawling: false,
    folders_done: 0,
    entries_done: 0,
    last_failure_run_id: 0,
    ...overrides,
  }
}

function render(overrides: Partial<CacheStatusItem>): string {
  return renderToStaticMarkup(<CacheStatusCell item={item(overrides)} />)
}

beforeEach(() => setLang('zh-CN'))

describe('CacheStatusCell', () => {
  test('a running crawl draws the status and the progress as two titled lines', () => {
    const html = render({ crawling: true, folders_done: 3, entries_done: 120 })
    expect(html).toContain('class="cache-status-line muted" title="正在索引">正在索引</div>')
    expect(html).toContain(
      'class="cache-status-line muted small" title="3 个目录，120 个条目">3 个目录，120 个条目</div>',
    )
    expect(html).toContain('class="small cache-status-col"')
  })

  test('a finished crawl goes back to one line', () => {
    const html = render({ status: 'indexed', indexed_at: 'T1' })
    expect(html).toContain('title="已索引"')
    expect(html.match(/cache-status-line/g)).toHaveLength(1)
  })

  test('a failure keeps the error and the retry moment on separate lines', () => {
    const html = render({
      status: 'failed',
      error: 'pikpak: unexpected EOF',
      next_retry_at: '2026-12-12T05:00:00Z',
    })
    expect(html).toContain('class="cache-status-line cache-error"')
    expect(html).toContain('索引失败：pikpak: unexpected EOF')
    expect(html.match(/cache-status-line/g)).toHaveLength(2)
  })
})