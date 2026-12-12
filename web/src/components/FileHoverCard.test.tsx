import { renderToStaticMarkup } from 'react-dom/server'
import { beforeEach, describe, expect, test } from 'vitest'
import FileHoverCard from './FileHoverCard'
import { setLang } from '../i18n'
import type { FileItem } from '../files'

const video: FileItem = {
  id: 'v1',
  parent_id: '',
  name: '演示视频.mkv',
  kind: 'drive#file',
  size: 1024 * 1024,
  category: 'VIDEO',
  modified_time: '2026-12-12T10:00:00Z',
}

beforeEach(() => setLang('zh-CN'))

describe('FileHoverCard', () => {
  test('左侧缩略图，右侧名称、类型、大小、账号', () => {
    const html = renderToStaticMarkup(
      <FileHoverCard
        file={video}
        info={{ thumb: '/api/thumb?file_id=v1', account: '账号 A' }}
        position={{ left: 10, top: 20 }}
      />,
    )
    expect(html).toContain('class="file-hover-card"')
    expect(html).toContain('file-hover-card-img')
    expect(html).toContain('演示视频.mkv')
    expect(html).toContain('视频')
    expect(html).toContain('账号 A')
  })
  test('没有缩略图时回退到类型图标', () => {
    const html = renderToStaticMarkup(
      <FileHoverCard file={video} info={{}} position={{ left: 10, top: 20 }} />,
    )
    expect(html).not.toContain('file-hover-card-img')
    expect(html).toContain('file-hover-card-fallback')
    expect(html).toContain('<svg')
  })
})