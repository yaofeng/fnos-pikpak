import { renderToStaticMarkup } from 'react-dom/server'
import { beforeEach, describe, expect, test, vi } from 'vitest'
import DesktopTokens from './DesktopTokens'
import { setLang } from '../i18n'

beforeEach(() => {
  vi.unstubAllGlobals()
  setLang('zh-CN')
})

describe('DesktopTokens', () => {
  test('web 模式渲染桌面客户端令牌卡片与生成入口', () => {
    const html = renderToStaticMarkup(<DesktopTokens />)
    expect(html).toContain('桌面客户端')
    expect(html).toContain('生成令牌')
    expect(html).toContain('生成的令牌只会显示一次')
  })
  test('桌面模式不渲染管理入口', () => {
    vi.stubGlobal('window', { __PIKPAK_DESKTOP__: true, location: { pathname: '/p/abc/' } })
    expect(renderToStaticMarkup(<DesktopTokens />)).toBe('')
  })
})