import { describe, expect, test } from 'vitest'
import type { FileItem } from './files'
import {
  groupHitsByShare,
  imageWindow,
  openInitialPath,
  openLocationPath,
  relativePathLabel,
  searchResultNote,
  searchShowsOnlyDescendants,
  stackFromInitialPath,
  type PathNode,
  type ShareSearchHit,
} from './shareSearch'

function node(id: string, name = id): PathNode {
  return { id, name }
}

function hit(fileID: string, name: string, path: PathNode[]): ShareSearchHit {
  return {
    id: fileID,
    file_id: fileID,
    parent_id: path.length ? path[path.length - 1].id : '',
    name,
    kind: 'drive#file',
    size: 0,
    share_id: 'share-1',
    share_title: 'share',
    path,
  }
}

describe('groupHitsByShare', () => {
  test('groups hits by share and keeps first-seen share order', () => {
    const a1 = { ...hit('f1', 'one', []), share_id: 'A' }
    const b1 = { ...hit('f2', 'two', []), share_id: 'B' }
    const a2 = { ...hit('f3', 'three', []), share_id: 'A' }
    const groups = groupHitsByShare([a1, b1, a2])
    expect([...groups.keys()]).toEqual(['A', 'B'])
    expect(groups.get('A')?.map((h) => h.id)).toEqual(['f1', 'f3'])
    expect(groups.get('B')?.map((h) => h.id)).toEqual(['f2'])
  })

  test('an empty selection has no groups', () => {
    expect(groupHitsByShare([]).size).toBe(0)
  })
})

describe('stackFromInitialPath', () => {
  test('keeps a path that already starts with the skipped root', () => {
    const skipped = node('A')
    const path = [node('A'), node('B')]
    expect(stackFromInitialPath(path, skipped)).toBe(path)
  })

  test('falls back to the skipped root when the path is empty', () => {
    const skipped = node('A')
    expect(stackFromInitialPath([], skipped)).toEqual([skipped])
  })

  test('keeps the path unchanged when there is no skipped root', () => {
    const path = [node('A'), node('B')]
    expect(stackFromInitialPath(path, null)).toBe(path)
    expect(stackFromInitialPath([], null)).toEqual([])
  })

  // A path that does not start with the skipped root is used as given: the
  // caller does not fabricate a crumb for a level the user cannot reach.
  test('keeps an unrelated path unchanged even with a skipped root', () => {
    const path = [node('X'), node('Y')]
    expect(stackFromInitialPath(path, node('A'))).toBe(path)
  })
})

describe('relativePathLabel', () => {
  test('drops the common prefix and joins the remainder', () => {
    const current = [node('A'), node('B')]
    const path = [node('A', 'Alpha'), node('B', 'Beta'), node('C', 'Gamma'), node('D', 'Delta')]
    expect(relativePathLabel(path, current)).toBe('Gamma › Delta')
  })

  test('returns an empty label when the path is the current folder', () => {
    expect(relativePathLabel([node('A'), node('B')], [node('A'), node('B')])).toBe('')
  })

  test('returns the whole path when it does not share the current prefix', () => {
    expect(relativePathLabel([node('X', 'Xi'), node('Y', 'Yi')], [node('A', 'Alpha')])).toBe('Xi › Yi')
  })

  test('returns an empty label for an empty path', () => {
    expect(relativePathLabel([], [node('A')])).toBe('')
  })
})

describe('openInitialPath', () => {
  test('a folder hit appends the folder itself to its parent path', () => {
    expect(openInitialPath(hit('F', 'Folder', [node('A'), node('B')]), true)).toEqual([
      node('A'),
      node('B'),
      node('F', 'Folder'),
    ])
  })

  test('a file hit keeps only its parent path', () => {
    const parent = [node('A'), node('B')]
    expect(openInitialPath(hit('F', 'File', parent), false)).toBe(parent)
  })

  test('a folder hit at the share root is the folder itself', () => {
    expect(openInitialPath(hit('F', 'Folder', []), true)).toEqual([node('F', 'Folder')])
  })

  test('a file hit at the share root opens the root', () => {
    expect(openInitialPath(hit('F', 'File', []), false)).toEqual([])
  })
})

describe('openLocationPath', () => {
  test('a folder hit opens the folder itself', () => {
    const folder = { ...hit('F', 'Folder', [node('A')]), kind: 'drive#folder' }
    expect(openLocationPath(folder)).toEqual([node('A'), node('F', 'Folder')])
  })

  test('a file hit opens the folder that holds it', () => {
    const parent = [node('A'), node('B')]
    expect(openLocationPath(hit('F', 'File', parent))).toBe(parent)
  })
})

describe('searchResultNote', () => {
  test('reports the shown count and the full total when the page was capped', () => {
    expect(searchResultNote({ total: 900, truncated: true }, 500)).toEqual({
      shown: 500,
      total: 900,
      totalAtLeast: false,
    })
  })

  test('marks a bounded short-word search whose total is a lower bound', () => {
    expect(searchResultNote({ total: 500, truncated: true, total_at_least: true }, 200)).toEqual({
      shown: 200,
      total: 500,
      totalAtLeast: true,
    })
  })

  test('also reports it when the server flagged truncation without a larger total', () => {
    expect(searchResultNote({ total: 200, truncated: true }, 200)).toEqual({
      shown: 200,
      total: 200,
      totalAtLeast: false,
    })
  })

  test('returns nothing for a complete page or no answer', () => {
    expect(searchResultNote({ total: 12, truncated: false }, 12)).toBeNull()
    expect(searchResultNote(null, 12)).toBeNull()
  })
})

describe('searchShowsOnlyDescendants', () => {
  test('flags results that all came from subfolders', () => {
    expect(searchShowsOnlyDescendants({ total: 3, local_total: 0 })).toBe(true)
  })

  test('stays quiet when a local match exists, nothing matched, or the field is absent', () => {
    expect(searchShowsOnlyDescendants({ total: 3, local_total: 1 })).toBe(false)
    expect(searchShowsOnlyDescendants({ total: 0, local_total: 0 })).toBe(false)
    expect(searchShowsOnlyDescendants({ total: 3 })).toBe(false)
    expect(searchShowsOnlyDescendants(null)).toBe(false)
  })
})

function item(id: string, name: string): FileItem {
  return { id, parent_id: '', name, kind: 'drive#file', size: 0 }
}

describe('imageWindow', () => {
  test('keeps only images and points index at the start', () => {
    const rows = [
      item('v', 'clip.mp4'),
      item('i1', 'one.jpg'),
      { ...item('d', 'album.JPG'), kind: 'drive#folder' },
      item('i2', 'two.png'),
      item('x', 'notes.txt'),
    ]
    const got = imageWindow(rows, 'i2')
    expect(got.items.map((f) => f.id)).toEqual(['i1', 'i2'])
    expect(got.index).toBe(1)
  })

  test('reports index -1 when the start row is not an image', () => {
    const rows = [item('v', 'clip.mp4'), item('i1', 'one.jpg')]
    expect(imageWindow(rows, 'v')).toEqual({ items: [rows[1]], index: -1 })
  })

  test('reports index -1 when the start id is absent', () => {
    expect(imageWindow([item('i1', 'one.jpg')], 'missing').index).toBe(-1)
    expect(imageWindow([], 'missing')).toEqual({ items: [], index: -1 })
  })
})
