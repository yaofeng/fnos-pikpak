import { describe, expect, test } from 'vitest'
import { openInitialPath, relativePathLabel, stackFromInitialPath, type PathNode, type ShareSearchHit } from './shareSearch'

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
})