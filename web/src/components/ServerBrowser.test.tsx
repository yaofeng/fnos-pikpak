import { renderToStaticMarkup } from 'react-dom/server'
import { beforeEach, describe, expect, test } from 'vitest'
import ServerBrowser from './ServerBrowser'
import { setLang } from '../i18n'

beforeEach(() => setLang('zh-CN'))

describe('ServerBrowser', () => {
  test('renders title and close control for both modes', () => {
    for (const mode of ['dir', 'files'] as const) {
      const html = renderToStaticMarkup(
        <ServerBrowser mode={mode} title="选择飞牛目录" onPick={() => undefined} onClose={() => undefined} />,
      )
      expect(html).toContain('选择飞牛目录')
      expect(html).toContain('关闭')
    }
  })
})