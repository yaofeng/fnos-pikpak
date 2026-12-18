import { renderToStaticMarkup } from 'react-dom/server'
import { beforeEach, describe, expect, test } from 'vitest'
import FileHoverCard from './FileHoverCard'
import { setLang } from '../i18n'
import type { FileItem } from '../files'

const video: FileItem = {
  id: 'v1',
  parent_id: '',
  name: 'clip.mkv',
  kind: 'drive#file',
  size: 1024 * 1024,
  category: 'VIDEO',
  modified_time: '2026-12-12T10:00:00Z',
}

beforeEach(() => setLang('zh-CN'))

describe('FileHoverCard', () => {
  test('列表模式：左侧缩略图，右侧名称、大小、账号，无类型行', () => {
    const html = renderToStaticMarkup(
      <FileHoverCard
        file={video}
        info={{ layout: 'list', thumb: '/api/thumb?file_id=v1', account: '账号 A' }}
        position={{ left: 10, top: 20 }}
      />,
    )
    expect(html).toContain('class="file-hover-card"')
    expect(html).toContain('file-hover-card-img')
    expect(html).toContain('clip.mkv')
    expect(html).toContain('账号 A')
    // 文件类型行已移除；clip.mkv 不含类型词，断言整段类型文案不再出现。
    expect(html).not.toContain('>视频<')
  })

  test('长文件名完整渲染，不截断占位，也不带原生 title 提示', () => {
    const longName = '年度旅行照片与视频合集_这是一个非常非常长的文件名用于验证悬停浮窗完整显示.mp4'
    const html = renderToStaticMarkup(
      <FileHoverCard file={{ ...video, name: longName }} info={{ layout: 'list' }} position={{ left: 10, top: 20 }} />,
    )
    expect(html).toContain(longName)
    expect(html).not.toContain('file-hover-card-name-placeholder')
    expect(html).not.toContain('title=')
  })

  test('列表模式没有缩略图时回退到类型图标', () => {
    const html = renderToStaticMarkup(
      <FileHoverCard file={video} info={{ layout: 'list' }} position={{ left: 10, top: 20 }} />,
    )
    expect(html).not.toContain('file-hover-card-img')
    expect(html).toContain('file-hover-card-fallback')
    expect(html).toContain('<svg')
  })

  test('图标模式只有文字栏，不渲染缩略图或回退图标', () => {
    const html = renderToStaticMarkup(
      <FileHoverCard
        file={video}
        info={{ layout: 'grid', account: '账号 A' }}
        position={{ left: 10, top: 20 }}
      />,
    )
    expect(html).toContain('class="file-hover-card text-only"')
    expect(html).not.toContain('file-hover-card-thumb')
    expect(html).not.toContain('file-hover-card-img')
    expect(html).not.toContain('file-hover-card-fallback')
    expect(html).toContain('clip.mkv')
    expect(html).toContain('账号 A')
    expect(html).not.toContain('>视频<')
  })
})