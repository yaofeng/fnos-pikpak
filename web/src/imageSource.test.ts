import { describe, expect, test } from 'vitest'
import { imageSourcePath, normalizeImageURLs } from './imageSource'

describe('imageSourcePath', () => {
  test('分享来源走 share/file，并编码参数', () => {
    expect(imageSourcePath({ shareId: 'VO a/b' }, 'f 1')).toBe(
      'share/file?share_id=VO%20a%2Fb&file_id=f%201',
    )
  })
  test('自有文件来源走 play/{id} 并带账号', () => {
    expect(imageSourcePath({ account: 'acct-a' }, 'f1')).toBe('play/f1?account=acct-a')
    expect(imageSourcePath({}, 'f1')).toBe('play/f1')
  })
  test('同时有 shareId 和 account 时以分享为准', () => {
    expect(imageSourcePath({ shareId: 'S1', account: 'acct-a' }, 'f1')).toBe(
      'share/file?share_id=S1&file_id=f1',
    )
  })
})

describe('normalizeImageURLs', () => {
  test('自有文件没有 download_url 时用 stream_url 顶替', () => {
    const got = normalizeImageURLs({
      file_id: 'f1',
      name: 'a.jpg',
      mime: 'image/jpeg',
      size: 3,
      stream_url: '/api/stream/f1?t=x',
    })
    expect(got.download_url).toBe('/api/stream/f1?t=x')
  })
  test('分享来源保留服务端给的 download_url', () => {
    const got = normalizeImageURLs({
      file_id: 'sf1',
      name: 'a.jpg',
      mime: 'image/jpeg',
      size: 3,
      stream_url: '/api/share/stream/sf1?t=x',
      download_url: '/api/share/download/sf1?t=y',
    })
    expect(got.download_url).toBe('/api/share/download/sf1?t=y')
  })
})