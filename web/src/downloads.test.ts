import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from './api'
import { downloadErrorMessage, markActionLabel, markDownloads, queueDownloads } from './downloads'

const post = vi.hoisted(() => vi.fn())

vi.mock('./api', async () => {
  const actual = await vi.importActual<typeof import('./api')>('./api')
  return { ...actual, apiPost: post }
})

beforeEach(() => post.mockReset())

describe('queueDownloads', () => {
  it('reports how many files were queued', async () => {
    post.mockResolvedValue({ created: ['a', 'b'], skipped: [] })
    await expect(queueDownloads([{ file_id: 'a', account_id: 'a1' }, { file_id: 'b', account_id: 'a1' }])).resolves.toBe(
      '已加入下载队列：2 个。可在「传输」中查看进度。',
    )
    expect(post).toHaveBeenCalledWith('downloads', {
      items: [
        { file_id: 'a', account_id: 'a1' },
        { file_id: 'b', account_id: 'a1' },
      ],
    })
  })

  it('queueDownloads 发送 items 数组', async () => {
    // mock fetch，断言 body 为 {"items":[{file_id,account_id}]}
    post.mockResolvedValue({ created: ['a'], skipped: [] })
    await queueDownloads([{ file_id: 'f1', account_id: 'a1' }])
    expect(post).toHaveBeenCalledWith('downloads', { items: [{ file_id: 'f1', account_id: 'a1' }] })
  })

  it('says when a same-name file was skipped', async () => {
    post.mockResolvedValue({ created: ['a'], skipped: ['b'] })
    await expect(
      queueDownloads([
        { file_id: 'a', account_id: 'a1' },
        { file_id: 'b', account_id: 'a1' },
      ]),
    ).resolves.toBe('已加入下载队列：1 个，跳过 1 个同名文件。可在「传输」中查看进度。')
  })
})

describe('downloadErrorMessage', () => {
  it('points at the settings when no folder is configured', () => {
    const err = new ApiError(400, 'download_dir_unset', 'no dir', '')
    expect(downloadErrorMessage(err)).toBe('还没有设置默认下载目录，请到「设置 → 传输」指定一个目录。')
  })

  it('passes any other failure through', () => {
    expect(downloadErrorMessage(new Error('boom'))).toBe('boom')
  })
})

describe('queueDownloads（en）', () => {
  it('英文入队提示', async () => {
    post.mockResolvedValue({ created: ['a'], skipped: ['x', 'y'] })
    await expect(
      queueDownloads([{ file_id: 'a', account_id: 'a1' }], 'en'),
    ).resolves.toBe('Queued 1 downloads, 2 same-name file(s) skipped. Track them under Transfers.')
  })
})

describe('downloadErrorMessage（en）', () => {
  it('英文目录未设置提示', () => {
    const err = new ApiError(400, 'download_dir_unset', 'zh', '400 download_dir_unset: zh')
    expect(downloadErrorMessage(err, 'en')).toBe(
      'No default download folder is set. Pick one under Settings → Transfers.',
    )
  })
})

describe('markDownloads', () => {
  it('posts both identity shapes', async () => {
    post.mockResolvedValue({ ok: true, updated: 2 })
    await markDownloads(
      [
        { share_id: 'VO1', file_id: 'sf1', name: 'a.mp4', owner: 'alice' },
        { copy_file_id: 'df1' },
      ],
      true,
    )
    expect(post).toHaveBeenCalledWith('download-history/mark', {
      downloaded: true,
      items: [
        { share_id: 'VO1', file_id: 'sf1', name: 'a.mp4', owner: 'alice' },
        { copy_file_id: 'df1' },
      ],
    })
  })

  it('says when the mark was cleared', async () => {
    post.mockResolvedValue({ ok: true, updated: 1 })
    await expect(markDownloads([{ copy_file_id: 'df1' }], false)).resolves.toBe('已标记为未下载')
  })
})

describe('markActionLabel', () => {
  it('picks 未下载 only when every item is downloaded', () => {
    expect(markActionLabel([])).toBeNull()
    expect(markActionLabel([{ downloaded: true }, { downloaded: true }])).toBe('标记为未下载')
    expect(markActionLabel([{ downloaded: true }, {}])).toBe('标记为已下载')
  })
})
