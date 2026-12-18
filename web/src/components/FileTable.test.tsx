import { renderToStaticMarkup } from 'react-dom/server'
import { describe, expect, test } from 'vitest'
import FileTable from './FileTable'
import type { FileItem } from '../files'

const longName = '年度旅行照片与视频合集_这是一个非常非常长的文件名用于验证悬停提示.mp4'

const item: FileItem = {
  id: 'f1',
  parent_id: '',
  name: longName,
  kind: 'drive#file',
  size: 2048,
  category: 'VIDEO',
  modified_time: '2026-12-12T10:00:00Z',
  account_name: '账号 A',
}

describe('FileTable', () => {
  test('文件名不再带原生 title 提示，避免悬停时覆盖详情浮窗', () => {
    const html = renderToStaticMarkup(<FileTable items={[item]} />)
    expect(html).toContain(longName)
    expect(html).toMatch(/class="name-text"/)
    expect(html).not.toMatch(/class="name-text"[^>]*title=/)
    expect(html).not.toContain('@账号 A')
  })
})