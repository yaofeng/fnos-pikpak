import { renderToStaticMarkup } from 'react-dom/server'
import { beforeEach, describe, expect, test } from 'vitest'
import DesktopConnect from './DesktopConnect'
import { setLang } from '../i18n'

beforeEach(() => setLang('zh-CN'))

describe('DesktopConnect', () => {
  test('has server URL and password token fields and a connect button', () => {
    const html = renderToStaticMarkup(<DesktopConnect onConnected={() => undefined} initialServerURL="http://nas:8788" />)
    expect(html).toContain('http://nas:8788')
    expect(html).toContain('type="password"')
    expect(html).toContain('连接服务器')
    expect(html).toContain('令牌')
  })
  test('shows the reconnect notice when a token was revoked', () => {
    const html = renderToStaticMarkup(<DesktopConnect onConnected={() => undefined} notice="设备令牌已撤销，请在飞牛网页端重新生成" />)
    expect(html).toContain('设备令牌已撤销')
  })
})