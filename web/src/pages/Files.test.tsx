// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'
import Files from './Files'
import { configureDirCache } from '../dirCache'
import { setLang } from '../i18n'
import { getToasts, resetToasts } from '../toast'

const h = vi.hoisted(() => ({
  apiGet: vi.fn(),
  apiGetQuiet: vi.fn(),
  apiPost: vi.fn(),
  apiPatch: vi.fn(),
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
    apiGetQuiet: h.apiGetQuiet,
    apiPost: h.apiPost,
    apiPatch: h.apiPatch,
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

describe('Files 打开逻辑', () => {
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
  const imageItems = [
    {
      id: 'img1',
      parent_id: '',
      name: 'photo1.jpg',
      kind: 'drive#file',
      size: 100,
      category: 'IMAGE',
      modified_time: '2026-12-12T10:00:00Z',
      account_id: 'acc-b',
    },
    {
      id: 'img2',
      parent_id: '',
      name: 'photo2.png',
      kind: 'drive#file',
      size: 200,
      category: 'IMAGE',
      modified_time: '2026-12-12T10:00:00Z',
      account_id: 'acc-b',
    },
  ]
  const otherItems = [
    {
      id: 'doc1',
      parent_id: '',
      name: 'manual.pdf',
      kind: 'drive#file',
      size: 300,
      category: 'DOCUMENT',
      modified_time: '2026-12-12T10:00:00Z',
      account_id: 'acc-b',
    },
    {
      id: 'zip1',
      parent_id: '',
      name: 'archive.zip',
      kind: 'drive#file',
      size: 400,
      category: 'ARCHIVE',
      modified_time: '2026-12-12T10:00:00Z',
      account_id: 'acc-b',
    },
    {
      id: 'aud1',
      parent_id: '',
      name: 'song.mp3',
      kind: 'drive#file',
      size: 500,
      category: 'AUDIO',
      modified_time: '2026-12-12T10:00:00Z',
      account_id: 'acc-b',
    },
    {
      id: 'dir1',
      parent_id: '',
      name: 'docs',
      kind: 'drive#folder',
      size: 0,
      modified_time: '2026-12-12T10:00:00Z',
      account_id: 'acc-b',
    },
  ]

  function mockApi(items: any[], play?: (path: string) => any) {
    h.apiGet.mockImplementation(async (path: string) => {
      if (path.startsWith('files')) return { items, next_page_token: '' }
      if (path.startsWith('play/')) {
        if (!play) throw new Error('unexpected play request: ' + path)
        return play(path)
      }
      return { items: [], next_page_token: '' }
    })
    h.apiGetQuiet.mockImplementation(async (path: string) => {
      if (path.startsWith('files')) return { items, next_page_token: '' }
      return { items: [], next_page_token: '' }
    })
  }

  function playInfoFor(id: string, directURL?: string) {
    const name = id === 'v1' ? 'movie.mp4' : id === 'img1' ? 'photo1.jpg' : 'photo2.png'
    const mime = id === 'v1' ? 'video/mp4' : id === 'img1' ? 'image/jpeg' : 'image/png'
    return {
      file_id: id,
      name,
      mime,
      size: 100,
      stream_url: `/api/stream/${id}?t=x`,
      ...(directURL ? { direct_url: directURL } : {}),
    }
  }

  async function dblclick(selector: string) {
    const el = container.querySelector(selector)
    if (!el) throw new Error(`element not found: ${selector}`)
    await act(async () => {
      el.dispatchEvent(new MouseEvent('dblclick', { bubbles: true, cancelable: true }))
      await flush()
    })
    await act(async () => {
      await flush()
    })
  }

  function playCalls() {
    return h.apiGet.mock.calls.map((c) => String(c[0])).filter((p) => p.startsWith('play/'))
  }

  test('双击视频（大图标视图）：内置播放器按行账号请求 play 并播放', async () => {
    mockApi([videoItem], () => playInfoFor('v1'))
    await mount()
    await dblclick('.tile[data-file-id="v1"]')
    expect(playCalls()).toEqual(['play/v1?account=acc-b'])
    expect(container.querySelector('video')).not.toBeNull()
    expect(h.openInIINA).not.toHaveBeenCalled()
  })

  test('双击视频（列表视图）：同样打开内置播放器', async () => {
    mockApi([videoItem], () => playInfoFor('v1'))
    await mount()
    const listButton = container.querySelector('button[aria-label="列表视图"]') as HTMLButtonElement
    await act(async () => {
      listButton.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }))
      await flush()
    })
    const row = container.querySelector('tr[data-file-id="v1"]')
    if (!row) throw new Error('row not found')
    await act(async () => {
      row.dispatchEvent(new MouseEvent('dblclick', { bubbles: true, cancelable: true }))
      await flush()
    })
    await act(async () => {
      await flush()
    })
    expect(playCalls()).toEqual(['play/v1?account=acc-b'])
    expect(container.querySelector('video')).not.toBeNull()
  })

  test('双击视频（IINA 设置）：跳转 IINA、不挂载内置播放器并提示', async () => {
    mockApi([videoItem], () => playInfoFor('v1', 'https://cdn.example.com/v1'))
    await mount()
    await dblclick('.tile[data-file-id="v1"]')
    expect(playCalls()).toEqual(['play/v1?account=acc-b'])
    expect(h.openInIINA).toHaveBeenCalledWith('https://cdn.example.com/v1')
    expect(container.querySelector('video')).toBeNull()
    expect(getToasts().some((toast) => toast.message.includes('IINA'))).toBe(true)
  })

  test('双击图片打开图片浮窗并按 shown 顺序轮播', async () => {
    mockApi(imageItems, (path) => {
      const id = path.slice('play/'.length).split('?')[0]
      return playInfoFor(id)
    })
    await mount()
    await dblclick('.tile[data-file-id="img1"]')
    expect(container.querySelector('.image-viewer')).not.toBeNull()
    expect(container.querySelector('.image-viewer-title')?.textContent).toBe('photo1.jpg')
    expect(container.querySelector('.image-viewer-count')?.textContent).toBe('1 / 2')
    await act(async () => {
      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }))
      await flush()
    })
    expect(container.querySelector('.image-viewer-title')?.textContent).toBe('photo2.png')
    expect(container.querySelector('.image-viewer-count')?.textContent).toBe('2 / 2')
  })

  test('双击 PDF、压缩包、音频不弹浮层也不请求 play', async () => {
    mockApi(otherItems)
    await mount()
    for (const id of ['doc1', 'zip1', 'aud1']) {
      await dblclick(`.tile[data-file-id="${id}"]`)
    }
    expect(container.querySelector('.modal-backdrop')).toBeNull()
    expect(container.querySelector('.player')).toBeNull()
    expect(playCalls()).toEqual([])
  })

  test('右键图片出现「预览」并打开图片浮窗', async () => {
    mockApi(imageItems, (path) => playInfoFor(path.slice('play/'.length).split('?')[0]))
    await mount()
    const tile = container.querySelector('.tile[data-file-id="img1"]')!
    await act(async () => {
      tile.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 40, clientY: 60 }))
      await flush()
    })
    const menu = container.querySelector('.context-menu')
    expect(menu).not.toBeNull()
    expect(menu!.textContent).toContain('预览')
    const preview = Array.from(menu!.querySelectorAll('button')).find((b) => b.textContent?.includes('预览'))
    expect(preview).toBeDefined()
    await act(async () => {
      preview!.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }))
      await flush()
    })
    await act(async () => {
      await flush()
    })
    expect(container.querySelector('.image-viewer')).not.toBeNull()
    expect(container.querySelector('.image-viewer-title')?.textContent).toBe('photo1.jpg')
  })

  test('右键视频点「播放」与双击走同一入口（含 IINA）', async () => {
    mockApi([videoItem], () => playInfoFor('v1', 'https://cdn.example.com/v1'))
    await mount()
    const tile = container.querySelector('.tile[data-file-id="v1"]')!
    await act(async () => {
      tile.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 40, clientY: 60 }))
      await flush()
    })
    const play = Array.from(container.querySelectorAll('.context-menu button')).find((b) =>
      b.textContent?.includes('播放'),
    )
    expect(play).toBeDefined()
    await act(async () => {
      play!.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }))
      await flush()
    })
    await act(async () => {
      await flush()
    })
    expect(playCalls()).toEqual(['play/v1?account=acc-b'])
    expect(h.openInIINA).toHaveBeenCalledWith('https://cdn.example.com/v1')
    expect(container.querySelector('video')).toBeNull()
    expect(container.querySelector('.context-menu')).toBeNull()
  })

  test('右键文件夹点「打开」后菜单关闭', async () => {
    mockApi(otherItems)
    await mount()
    const tile = container.querySelector('.tile[data-file-id="dir1"]')!
    await act(async () => {
      tile.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 40, clientY: 60 }))
      await flush()
    })
    const open = Array.from(container.querySelectorAll('.context-menu button')).find((b) =>
      b.textContent?.includes('打开'),
    )
    expect(open).toBeDefined()
    await act(async () => {
      open!.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }))
      await flush()
    })
    expect(container.querySelector('.context-menu')).toBeNull()
  })
})
