// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'
import Trash from './Trash'
import { configureDirCache } from '../dirCache'
import { setLang } from '../i18n'
import { getToasts, resetToasts } from '../toast'

const h = vi.hoisted(() => ({
  apiGet: vi.fn(),
  apiPost: vi.fn(),
  openInIINA: vi.fn(),
  accounts: null as any,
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
    apiGet: h.apiGet,
    apiPost: h.apiPost,
    basePath: '',
  }
})

vi.mock('../AccountContext', () => ({
  useAccounts: () => h.accounts,
}))

vi.mock('../iina', () => ({
  openInIINA: h.openInIINA,
  iinaURL: (url: string) => 'iina://weblink?url=' + encodeURIComponent(url),
}))

const accountList = [
  {
    id: 'acc-a',
    display_name: '个人主号',
    avatar: '',
    vip_type: '',
    vip_expire: '',
    status: 'active',
    quota_limit: 0,
    quota_usage: 0,
  },
  {
    id: 'acc-b',
    display_name: '影音收藏号',
    avatar: '',
    vip_type: '',
    vip_expire: '',
    status: 'active',
    quota_limit: 0,
    quota_usage: 0,
  },
]

function accountContext(scope = 'all') {
  return {
    accounts: accountList,
    byId: new Map(accountList.map((account) => [account.id, account])),
    scope,
    currentId: scope === 'all' ? 'acc-a' : scope,
    setCurrent: () => undefined,
    reload: async () => undefined,
  }
}

const flush = () => new Promise((resolve) => setTimeout(resolve, 0))

let container: HTMLDivElement
let root: Root | null = null

async function mount() {
  root = createRoot(container)
  await act(async () => {
    root!.render(<Trash />)
    await flush()
  })
}

async function unmount() {
  if (!root) return
  const current = root
  root = null
  await act(async () => {
    current.unmount()
    await flush()
  })
}

const videoItem = {
  id: 'v1',
  parent_id: '',
  name: 'movie.mp4',
  kind: 'drive#file',
  size: 2048,
  category: 'VIDEO',
  modified_time: '2026-12-12T10:00:00Z',
  account_id: 'acc-b',
}

function playInfo(directURL?: string) {
  return {
    file_id: 'v1',
    name: 'movie.mp4',
    mime: 'video/mp4',
    size: 2048,
    stream_url: '/api/stream/v1?t=x',
    ...(directURL ? { direct_url: directURL } : {}),
  }
}

beforeEach(() => {
  setLang('zh-CN')
  localStorage.clear()
  configureDirCache()
  ;(globalThis as any).IS_REACT_ACT_ENVIRONMENT = true
  vi.stubGlobal(
    'IntersectionObserver',
    class {
      observe() {}
      disconnect() {}
      unobserve() {}
      takeRecords() {
        return []
      }
    },
  )
  h.apiGet.mockReset()
  h.apiPost.mockReset()
  h.openInIINA.mockReset()
  resetToasts()
  h.accounts = accountContext()
  container = document.createElement('div')
  document.body.appendChild(container)
})

afterEach(async () => {
  await unmount()
  container.remove()
  vi.unstubAllGlobals()
  delete (globalThis as any).IS_REACT_ACT_ENVIRONMENT
})

async function dblclickVideo() {
  const row = container.querySelector('tr[data-file-id="v1"]')
  if (!row) throw new Error('video row not found')
  await act(async () => {
    row.dispatchEvent(new MouseEvent('dblclick', { bubbles: true, cancelable: true }))
    await flush()
  })
  await act(async () => {
    await flush()
  })
}

function playCalls() {
  return h.apiGet.mock.calls.map((c) => String(c[0])).filter((p) => p.startsWith('play/'))
}

describe('Trash 视频打开逻辑', () => {
  test('双击视频：内置播放器按行账号请求 play 并播放', async () => {
    h.apiGet.mockImplementation(async (path: string) => {
      if (path.startsWith('trash')) return { items: [videoItem], next_page_token: '' }
      if (path.startsWith('play/')) return playInfo()
      return { items: [], next_page_token: '' }
    })
    await mount()
    await dblclickVideo()
    expect(playCalls()).toEqual(['play/v1?account=acc-b'])
    expect(container.querySelector('video')).not.toBeNull()
    expect(h.openInIINA).not.toHaveBeenCalled()
  })

  test('双击视频（IINA 设置）：跳转 IINA、不挂载内置播放器并提示', async () => {
    h.apiGet.mockImplementation(async (path: string) => {
      if (path.startsWith('trash')) return { items: [videoItem], next_page_token: '' }
      if (path.startsWith('play/')) return playInfo('https://cdn.example.com/v1')
      return { items: [], next_page_token: '' }
    })
    await mount()
    await dblclickVideo()
    expect(playCalls()).toEqual(['play/v1?account=acc-b'])
    expect(h.openInIINA).toHaveBeenCalledWith('https://cdn.example.com/v1')
    expect(container.querySelector('video')).toBeNull()
    expect(getToasts().some((toast) => toast.message.includes('IINA'))).toBe(true)
  })
})
