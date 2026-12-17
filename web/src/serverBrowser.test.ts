import { describe, expect, test } from 'vitest'
import { joinServerPath, parentOf, sortBrowserEntries, togglePicked } from './serverBrowser'

describe('server browser paths', () => {
  test('parent and join on unix server paths', () => {
    expect(parentOf('/vol1/movies')).toBe('/vol1')
    expect(parentOf('/vol1')).toBe('/')
    expect(parentOf('/')).toBeNull()
    expect(joinServerPath('/vol1/movies', 'a.mp4')).toBe('/vol1/movies/a.mp4')
    expect(joinServerPath('/', 'a.mp4')).toBe('/a.mp4')
  })
  test('directories first then case-insensitive name', () => {
    const sorted = sortBrowserEntries([
      { name: 'b.txt', is_dir: false, size: 1 },
      { name: 'A', is_dir: true, size: 0 },
      { name: 'a2', is_dir: false, size: 1 },
    ])
    expect(sorted.map((e) => e.name)).toEqual(['A', 'a2', 'b.txt'])
  })
  test('toggles picked files', () => {
    expect(togglePicked([], '/a')).toEqual(['/a'])
    expect(togglePicked(['/a'], '/a')).toEqual([])
    expect(togglePicked(['/a'], '/b')).toEqual(['/a', '/b'])
  })
})