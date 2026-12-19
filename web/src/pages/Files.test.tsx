// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'
import Files from './Files'
import { configureDirCache } from '../dirCache'
import { setLang } from '../i18n'

const h = vi.hoisted(() => ({
  apiGet: vi.fn(),
  apiGetQuiet: vi.fn(),
  apiPost: vi.fn(),
  apiPatch: vi.fn(),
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
    apiGetQuiet: h.apiGetQuiet,
    apiPost: h.apiPost,
    apiPatch: h.apiPatch,
    basePath: '',
  }
})

vi.mock('../AccountContext', () => ({
  useAccounts: () => h.accounts,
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
  {
    id: 'acc-c',
    display_name: '工作备份号',
    avatar: '',
    vip_type: '',
    vip_expire: '',
    status: 'reauth_required',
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
    root!.render(<Files />)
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

function buttonByText(label: string): HTMLButtonElement {
  const button = Array.from(container.querySelectorAll('button')).find((item) =>
    item.textContent?.includes(label),
  )
  if (!button) throw new Error(`button not found: ${label}`)
  return button
}

const accountErrorPage = {
  items: [
    {
      id: 'f1',
      parent_id: '',
      name: 'a.mp4',
      kind: 'drive#file',
      size: 1024,
      category: 'VIDEO',
      modified_time: '2026-12-12T10:00:00Z',
      account_id: 'acc-a',
    },
  ],
  next_page_token: '',
  account_errors: [{ account_id: 'acc-c', account_name: '工作备份号', error: '授权已失效' }],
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
  h.apiGet.mockReset().mockResolvedValue({ items: [], next_page_token: '' })
  h.apiGetQuiet.mockReset().mockResolvedValue({ items: [], next_page_token: '' })
  h.apiPost.mockReset()
  h.apiPatch.mockReset()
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

describe('Files toolbar more menu', () => {
  test('点击「更多」后菜单保持打开，且这次点击不会冒泡到 window 触发关闭监听', async () => {
    await mount()
    // 菜单打开后 Files 会在 window 上挂一个 click 监听来关闭菜单。真实浏览器
    // 里被动 effect 可能在这次 click 冒泡完之前注册，从而立刻关掉刚开的菜单；
    // 因此打开菜单的这次 click 不能到达 window。
    const reachedWindow = vi.fn()
    window.addEventListener('click', reachedWindow)
    try {
      const more = buttonByText('更多')
      await act(async () => {
        more.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }))
      })
    } finally {
      window.removeEventListener('click', reachedWindow)
    }
    expect(reachedWindow).not.toHaveBeenCalled()
    expect(container.querySelector('.context-menu')).not.toBeNull()

    // 之后点击别处仍然关闭菜单。
    await act(async () => {
      document.body.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }))
    })
    expect(container.querySelector('.context-menu')).toBeNull()
  })

  test('行右键菜单打开时点击「更多」也能切到工具栏菜单并保持打开', async () => {
    h.apiGet.mockResolvedValue({
      items: [
        {
          id: 'f1',
          parent_id: '',
          name: 'a.mp4',
          kind: 'drive#file',
          size: 1024,
          category: 'VIDEO',
          modified_time: '2026-12-12T10:00:00Z',
          account_id: 'acc-a',
        },
      ],
      next_page_token: '',
    })
    await mount()
    const tile = container.querySelector('.tile')
    expect(tile).not.toBeNull()
    await act(async () => {
      tile!.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 40, clientY: 60 }))
    })
    expect(container.querySelector('.context-menu')).not.toBeNull()

    const more = buttonByText('更多')
    await act(async () => {
      more.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }))
    })
    const menu = container.querySelector('.context-menu')
    expect(menu).not.toBeNull()
    // The row menu carries 打开; the toolbar menu acts on the selection and
    // offers 全选 instead.
    expect(menu!.textContent).toContain('全选')
  })
})

test('第一行在刷新和筛选框之间提供窗口拖拽空白区', async () => {
  await mount()
  const nav = container.querySelector('.fm-nav')
  expect(nav).not.toBeNull()
  const children = Array.from(nav!.children)
  const refreshIndex = children.findIndex((el) => el.getAttribute('aria-label') === '刷新')
  const formIndex = children.findIndex((el) => el.classList.contains('fm-search'))
  const gapIndex = children.findIndex((el) => el.classList.contains('titlebar-drag-gap'))
  expect(refreshIndex).toBeGreaterThanOrEqual(0)
  expect(gapIndex).toBeGreaterThan(refreshIndex)
  expect(gapIndex).toBeLessThan(formIndex)
  expect(children[gapIndex].getAttribute('aria-hidden')).toBe('true')
})

describe('Files merged listing account errors', () => {
  test('重新挂载命中新鲜目录缓存时仍显示部分账号未加载的错误提示', async () => {
    h.apiGet.mockResolvedValue(accountErrorPage)
    await mount()
    expect(container.textContent).toContain('部分账号的文件没有加载：')
    expect(container.textContent).toContain('工作备份号')
    expect(h.apiGet).toHaveBeenCalledTimes(1)

    // 刷新页面或切换账号后回到合并视图会重新挂载 Files，命中同一份新鲜缓存。
    await unmount()
    await mount()
    expect(h.apiGet).toHaveBeenCalledTimes(1)
    expect(container.textContent).toContain('部分账号的文件没有加载：')
    expect(container.textContent).toContain('工作备份号')
  })

  test('过期缓存静默刷新得到的账号错误会写回缓存', async () => {
    const startedAt = 1_700_000_000_000
    let now = startedAt
    configureDirCache({ storage: window.localStorage, now: () => now, limit: 300 })
    h.apiGet.mockResolvedValue(accountErrorPage)
    h.apiGetQuiet.mockResolvedValue(accountErrorPage)

    await mount()
    expect(container.textContent).toContain('部分账号的文件没有加载：')
    expect(h.apiGet).toHaveBeenCalledTimes(1)

    await unmount()
    now = startedAt + 25 * 60 * 60 * 1000 // 超过 24h，缓存过期
    await mount()
    expect(h.apiGetQuiet).toHaveBeenCalledTimes(1)
    expect(container.textContent).toContain('部分账号的文件没有加载：')

    // 刷新后的缓存是新鲜的，再次挂载不再请求，错误提示仍在。
    await unmount()
    now += 1000
    await mount()
    expect(h.apiGet).toHaveBeenCalledTimes(1)
    expect(h.apiGetQuiet).toHaveBeenCalledTimes(1)
    expect(container.textContent).toContain('部分账号的文件没有加载：')
    expect(container.textContent).toContain('工作备份号')
  })
})