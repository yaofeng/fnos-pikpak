import { describe, expect, test } from 'vitest'
import { fileTypeKey, hoverCardPosition } from './hoverCard'
import type { FileItem } from './files'

function file(id: string, name: string, extra: Partial<FileItem> = {}): FileItem {
  return { id, parent_id: '', name, kind: 'drive#file', size: 0, ...extra }
}

describe('hoverCardPosition', () => {
  test('优先出现在条目右侧并垂直居中', () => {
    expect(
      hoverCardPosition(
        { left: 100, top: 200, right: 300, bottom: 240, width: 200, height: 40 },
        { width: 1200, height: 800 },
        { width: 320, height: 150 },
      ),
    ).toEqual({ left: 312, top: 145 })
  })
  test('右侧放不下时翻到左侧', () => {
    expect(
      hoverCardPosition(
        { left: 900, top: 100, right: 1100, bottom: 140, width: 200, height: 40 },
        { width: 1200, height: 800 },
        { width: 320, height: 150 },
      ),
    ).toEqual({ left: 568, top: 45 })
  })
  test('窄屏夹在视口内，不产生负坐标', () => {
    const got = hoverCardPosition(
      { left: 0, top: 100, right: 300, bottom: 140, width: 300, height: 40 },
      { width: 360, height: 640 },
      { width: 320, height: 150 },
    )
    expect(got.left).toBe(8)
    expect(got.top).toBeGreaterThanOrEqual(8)
  })
  test('底部越界时向上夹住', () => {
    const got = hoverCardPosition(
      { left: 100, top: 700, right: 300, bottom: 740, width: 200, height: 40 },
      { width: 1200, height: 800 },
      { width: 320, height: 150 },
    )
    expect(got.top).toBe(642)
  })
})

describe('fileTypeKey', () => {
  test('按 fileKind 给出类型文案键', () => {
    expect(fileTypeKey(file('v', 'a.mkv'))).toBe('hover.type_video')
    expect(fileTypeKey(file('i', 'a.jpg'))).toBe('hover.type_image')
    expect(fileTypeKey(file('a', 'a.zip'))).toBe('hover.type_archive')
    expect(fileTypeKey(file('d', 'd', { kind: 'drive#folder' }))).toBe('hover.type_folder')
    expect(fileTypeKey(file('x', 'a.bin'))).toBe('hover.type_other')
  })
})