import { describe, expect, test } from 'vitest'
import {
  dragFavorites,
  groupCards,
  groupKeyOf,
  groupLabelOf,
  groupLabelText,
  groupNameFromInput,
  groupVideoFavorites,
  isReservedGroupName,
  selectedFileIDs,
  ungroupedKey,
  unknownShareKey,
  type VideoFavorite,
} from './videoFavorites'

function fav(id: number, extra: Partial<VideoFavorite> = {}): VideoFavorite {
  return {
    id,
    share_id: 'VOabc123',
    file_id: 'sf' + id,
    name: 'v' + id + '.mp4',
    size: 1024,
    owner: '',
    share_title: '',
    display_name: '',
    group_label: '',
    restored: false,
    created_at: '2026-11-20T10:00:00Z',
    ...extra,
  }
}

describe('groupVideoFavorites', () => {
  test('groups by owner, then share title, then unknown', () => {
    const groups = groupVideoFavorites([
      fav(1, { owner: 'alice' }),
      fav(2, { owner: '', share_title: '资料' }),
      fav(3),
    ])
    expect(groups.map((g) => g.label)).toEqual(['alice', '资料', '未知分享'])
  })

  test('sorts a group by the edited display name, not by save time', () => {
    const groups = groupVideoFavorites([
      fav(1, { owner: 'alice', name: 'b.mp4', created_at: '2026-11-20T00:00:00Z' }),
      fav(2, { owner: 'alice', name: 'a.mp4', created_at: '2026-11-01T00:00:00Z' }),
      fav(3, { owner: 'alice', name: 'c.mp4', display_name: '000-intro.mp4' }),
    ])
    expect(groups[0].items.map((f) => f.id)).toEqual([3, 2, 1])
  })

  test('keeps the owner groups in the order they first appear', () => {
    const groups = groupVideoFavorites([
      fav(1, { owner: 'bob' }),
      fav(2, { owner: 'alice' }),
      fav(3, { owner: 'bob' }),
    ])
    expect(groups.map((g) => g.label)).toEqual(['bob', 'alice'])
    expect(groups[0].items).toHaveLength(2)
  })
})

describe('selectedFileIDs', () => {
  test('keys the grid selection by file id, as FileGrid looks it up', () => {
    const picked = [fav(1, { file_id: 'sf1' }), fav(2, { file_id: 'sf2' })]
    expect([...selectedFileIDs(picked)]).toEqual(['sf1', 'sf2'])
  })

  test('is empty when nothing is picked', () => {
    expect(selectedFileIDs([]).size).toBe(0)
  })
})

describe('local groups', () => {
  test('an explicit group label wins over the sharing user', () => {
    const groups = groupVideoFavorites([
      fav(1, { owner: 'alice', group_label: '我的功夫片' }),
      fav(2, { owner: 'alice' }),
    ])
    expect(groups.map((g) => g.label)).toEqual(['我的功夫片', 'alice'])
  })

  test('groupKeyOf names the group by the name it shows', () => {
    expect(groupKeyOf(fav(1, { group_label: '甲' }))).toBe('label:甲')
    expect(groupKeyOf(fav(1, { group_label: '甲', owner: 'bob' }))).toBe('label:甲')
    expect(groupKeyOf(fav(1, { owner: 'alice' }))).toBe('label:alice')
    expect(groupKeyOf(fav(1, { share_title: '资料' }))).toBe('label:资料')
    expect(groupKeyOf(fav(1))).toBe('label:未知分享')
  })

  // A group is its displayed name: a video shared by bob and a video filed
  // under the local label "bob" are one group.
  test('the same group name is one group, whatever its source', () => {
    const groups = groupVideoFavorites([
      fav(1, { owner: 'bob', created_at: '2026-11-01T00:00:00Z' }),
      fav(2, { owner: 'alice', group_label: 'bob', created_at: '2026-11-10T00:00:00Z' }),
      fav(3, { share_title: 'bob', created_at: '2026-11-20T00:00:00Z' }),
    ])
    expect(groups).toHaveLength(1)
    expect(groups[0].label).toBe('bob')
    expect(groups[0].items.map((f) => f.id)).toEqual([1, 2, 3])
  })
})

describe('group name helpers', () => {
  test('empty group_label still falls back to the sharing user', () => {
    expect(groupLabelOf(fav(1, { owner: 'alice', group_label: '' }))).toBe('alice')
  })

  test('the ungrouped sentinel does not fall back', () => {
    expect(groupLabelOf(fav(1, { owner: 'alice', group_label: ungroupedKey }))).toBe(ungroupedKey)
    expect(groupKeyOf(fav(1, { group_label: ungroupedKey }))).toBe('label:__ungrouped__')
  })

  test('groupLabelText translates the reserved labels only', () => {
    const t = (key: string) =>
      ({ 'videoFavorites.ungrouped': '未分组', 'videoFavorites.unknown_share': '未知分享' })[key] ?? key
    expect(groupLabelText(ungroupedKey, t)).toBe('未分组')
    expect(groupLabelText(unknownShareKey, t)).toBe('未知分享')
    expect(groupLabelText('我的功夫片', t)).toBe('我的功夫片')
  })

  test('groupNameFromInput maps blank to ungrouped and trims names', () => {
    expect(groupNameFromInput('  ')).toBe(ungroupedKey)
    expect(groupNameFromInput(' 新分组 ')).toBe('新分组')
    expect(isReservedGroupName(ungroupedKey)).toBe(true)
    expect(isReservedGroupName('')).toBe(false)
  })
})

describe('drag grouping', () => {
  test('groupCards includes every group plus an empty ungrouped card', () => {
    const cards = groupCards([fav(1, { owner: 'alice' }), fav(2, { owner: 'bob' })])
    expect(cards.map((c) => c.label)).toEqual(['alice', 'bob', '__ungrouped__'])
    expect(cards.at(-1)?.count).toBe(0)
  })

  test('groupCards counts ungrouped items when the group exists', () => {
    const cards = groupCards([
      fav(1, { group_label: ungroupedKey }),
      fav(2, { group_label: ungroupedKey }),
      fav(3, { owner: 'alice' }),
    ])
    expect(cards.find((c) => c.label === ungroupedKey)?.count).toBe(2)
  })

  test('dragging a selected item moves the whole selection', () => {
    const a = fav(1)
    const b = fav(2)
    const c = fav(3)
    expect(dragFavorites(a, [a, b])).toEqual([a, b])
    expect(dragFavorites(c, [a, b])).toEqual([c])
    expect(dragFavorites(a, [])).toEqual([a])
  })
})

describe('dock card ordering', () => {
  test('sorts group cards by name, with 未分组 pinned last', () => {
    const cards = groupCards([
      fav(1, { owner: 'bob' }),
      fav(2, { owner: 'alice' }),
      fav(3, { group_label: ungroupedKey }),
      fav(4, { owner: 'carol' }),
    ])
    expect(cards.map((c) => c.label)).toEqual(['alice', 'bob', 'carol', ungroupedKey])
  })

  test('keeps the synthesized empty 未分组 card last', () => {
    const cards = groupCards([fav(1, { owner: 'bob' }), fav(2, { owner: 'alice' })])
    expect(cards.map((c) => c.label)).toEqual(['alice', 'bob', ungroupedKey])
    expect(cards.at(-1)?.count).toBe(0)
  })
})
