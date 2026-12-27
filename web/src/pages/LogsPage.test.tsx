// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'
import LogsPage from './LogsPage'
import { setLang } from '../i18n'

const h = vi.hoisted(() => ({
  apiGetQuiet: vi.fn(),
}))

vi.mock('../api', () => {
  class ApiError extends Error {
    status: number
    code: string
    detail: string
    constructor(status: number, code: string, message: string, detail: string) {
      super(message)
      this.name = 'ApiError'
      this.status = status
      this.code = code
      this.detail = detail
    }
  }
  return {
    ApiError,
    apiGetQuiet: h.apiGetQuiet,
  }
})

const entry = {
  id: 1,
  ts: '2026-12-27T09:00:00Z',
  ts_ms: 1798362000000,
  level: 'INFO',
  msg: 'restore_submitted',
  request_id: 'req-old',
  fields: { task_id: 'task-42', share_id: 'VOabc123' },
}

const flush = () => new Promise((resolve) => setTimeout(resolve, 0))

let container: HTMLDivElement
let root: Root | null = null

async function mount() {
  root = createRoot(container)
  await act(async () => {
    root!.render(
      <MemoryRouter initialEntries={['/settings/logs']}>
        <LogsPage />
      </MemoryRouter>,
    )
    await flush()
  })
  await act(async () => {
    await flush()
  })
}

async function click(el: Element | null) {
  if (!el) throw new Error('element not found')
  await act(async () => {
    ;(el as HTMLElement).click()
    await flush()
  })
}

function inputByPlaceholder(placeholder: string): HTMLInputElement {
  const input = container.querySelector(`input[placeholder="${placeholder}"]`)
  if (!input) throw new Error(`input not found: ${placeholder}`)
  return input as HTMLInputElement
}

function queryPaths(): string[] {
  return h.apiGetQuiet.mock.calls.map((call) => String(call[0]))
}

beforeEach(() => {
  setLang('zh-CN')
  ;(globalThis as any).IS_REACT_ACT_ENVIRONMENT = true
  container = document.createElement('div')
  document.body.appendChild(container)
  h.apiGetQuiet.mockReset()
  h.apiGetQuiet.mockResolvedValue({ items: [entry], next_before_id: 0 })
})

afterEach(async () => {
  if (root) {
    const current = root
    root = null
    await act(async () => {
      current.unmount()
      await flush()
    })
  }
  container.remove()
  delete (globalThis as any).IS_REACT_ACT_ENVIRONMENT
})

describe('LogsPage task trace from a request timeline', () => {
  test('task id in row detail clears request_id in the form and list, and Search keeps the task filter', async () => {
    await mount()
    expect(queryPaths()[0]).toBe('logs?limit=100')

    // 按请求排查: the request timeline fills the form and reloads the list.
    const traceButton = Array.from(container.querySelectorAll('button.logs-link')).find(
      (btn) => btn.textContent === 'req-old',
    )
    await click(traceButton ?? null)
    expect(queryPaths().at(-1)).toBe('logs?limit=100&request_id=req-old')
    expect(inputByPlaceholder('按请求编号精确查询').value).toBe('req-old')
    expect(inputByPlaceholder('PikPak 任务编号').value).toBe('')

    // Expand the row and click its task id in the detail area.
    const row = container.querySelector('tr.logs-row')
    await click(row)
    const taskButton = Array.from(container.querySelectorAll('.logs-detail button.logs-link')).find(
      (btn) => btn.textContent === 'task-42',
    )
    await click(taskButton ?? null)

    // The list and the form both switch to the task filter, with no stale
    // request_id left behind.
    expect(queryPaths().at(-1)).toBe('logs?limit=100&task_id=task-42')
    expect(inputByPlaceholder('按请求编号精确查询').value).toBe('')
    expect(inputByPlaceholder('PikPak 任务编号').value).toBe('task-42')

    // Clicking 查询 again repeats the same task-filtered query.
    const searchButton = Array.from(container.querySelectorAll('form.logs-filters button')).find(
      (btn) => btn.textContent === '查询',
    )
    const callsBeforeSearch = h.apiGetQuiet.mock.calls.length
    await click(searchButton ?? null)
    expect(h.apiGetQuiet.mock.calls.length).toBe(callsBeforeSearch + 1)
    expect(queryPaths().at(-1)).toBe('logs?limit=100&task_id=task-42')
    expect(inputByPlaceholder('按请求编号精确查询').value).toBe('')
    expect(inputByPlaceholder('PikPak 任务编号').value).toBe('task-42')
  })
})
