// 视频收藏夹 groups saved videos under the name they show — the sharing user,
// a local group name, or the share title. Videos sharing a name are one group.

export type VideoFavorite = {
  id: number
  share_id: string
  file_id: string
  name: string
  size: number
  owner: string
  share_title: string
  display_name: string
  // group_label files the video under a local group name instead of its
  // sharing user; empty means "derive it from the share".
  group_label: string
  // restored says a copy already sits in Pack From Shared; 完整播放 reuses it
  // instead of restoring again, and the tile shows the check badge.
  restored: boolean
  // downloaded says the share file was downloaded at least once (computed per
  // response); its badge outranks the star and the check.
  downloaded?: boolean
  created_at: string
}

export type VideoFavoriteGroup = { key: string; label: string; items: VideoFavorite[] }

// GroupCard is one tile in the drag dock: a group and how many videos sit in
// it.
export type GroupCard = { key: string; label: string; count: number }

// unknownShareKey is the stable fallback label — the server builds group keys
// from it, so it must never change; the UI translates it at render time.
export const unknownShareKey = '未知分享'

// ungroupedKey is the reserved group_label meaning "no group". It is stored
// like any other label, so an old favourite with an empty group_label keeps
// grouping by its sharing user — only an explicit choice lands here.
export const ungroupedKey = '__ungrouped__'

// groupLabelOf is the name a saved video shows under: the local label if one
// was chosen, else the sharing user, else the share title, else 未知分享. The
// server builds the same name.
export function groupLabelOf(item: VideoFavorite): string {
  const label = item.group_label.trim()
  if (label === ungroupedKey) return ungroupedKey
  return label || item.owner.trim() || item.share_title.trim() || unknownShareKey
}

// groupLabelText turns a group key into the text the interface shows: the two
// reserved names are translated, every user-chosen name is shown as typed.
export function groupLabelText(label: string, t: (key: string) => string): string {
  if (label === ungroupedKey) return t('videoFavorites.ungrouped')
  if (label === unknownShareKey) return t('videoFavorites.unknown_share')
  return label
}

// groupNameFromInput maps the rename prompt's answer to the stored label: a
// blank answer means Ungrouped, not "fall back to the share".
export function groupNameFromInput(raw: string): string {
  const name = raw.trim()
  return name === '' ? ungroupedKey : name
}

// isReservedGroupName reports a typed reserved name, so the UI can refuse it
// instead of silently writing a label it translates.
export function isReservedGroupName(raw: string): boolean {
  return raw.trim() === ungroupedKey
}

// groupKeyOf names the group a saved video sits in. It is built from the
// displayed name alone, so videos that happen to share a name are one group,
// and 重命名分组 addresses them all.
export function groupKeyOf(item: VideoFavorite): string {
  return 'label:' + groupLabelOf(item)
}

export function groupVideoFavorites(items: VideoFavorite[]): VideoFavoriteGroup[] {
  const groups: VideoFavoriteGroup[] = []
  const byKey = new Map<string, VideoFavoriteGroup>()
  for (const item of items) {
    const label = groupLabelOf(item)
    const key = 'label:' + label
    let group = byKey.get(key)
    if (!group) {
      group = { key, label, items: [] }
      byKey.set(key, group)
      groups.push(group)
    }
    group.items.push(item)
  }
  for (const group of groups) {
    // Order by the name the person sees (the edited favourite name first), not
    // by when the video was saved: dragging no longer means sorting.
    const nameOf = (f: VideoFavorite) => f.display_name.trim() || f.name
    group.items.sort((a, b) => nameOf(a).localeCompare(nameOf(b), 'zh-CN'))
  }
  return groups
}

// groupCards lists every current group plus a 未分组 card, which is always
// present even when empty so a video can always be dragged there.
export function groupCards(items: VideoFavorite[]): GroupCard[] {
  const groups = groupVideoFavorites(items)
  const cards = groups.map((g) => ({ key: g.key, label: g.label, count: g.items.length }))
  if (!groups.some((g) => g.label === ungroupedKey)) {
    cards.push({ key: 'label:' + ungroupedKey, label: ungroupedKey, count: 0 })
  }
  // The dock reads as a list of named groups: sort by the displayed name the
  // same way the groups themselves are ordered. 未分组 is not a real group, so
  // it is pinned last instead of participating in the sort.
  const named = cards
    .filter((c) => c.label !== ungroupedKey)
    .sort((a, b) => a.label.localeCompare(b.label, 'zh-CN'))
  const ungrouped = cards.filter((c) => c.label === ungroupedKey)
  return [...named, ...ungrouped]
}

// dragFavorites is what a drag carries: the whole selection when the dragged
// video is part of it, otherwise just that video.
export function dragFavorites(f: VideoFavorite, picked: VideoFavorite[]): VideoFavorite[] {
  return picked.some((p) => p.id === f.id) ? picked : [f]
}

// FileGrid keys its tiles by file id, while the page selects favourites by
// their row id; this is the bridge between the two.
export function selectedFileIDs(picked: VideoFavorite[]): Set<string> {
  return new Set(picked.map((f) => f.file_id))
}
