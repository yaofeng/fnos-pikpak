import { isFolder, isImage, type FileItem } from './files'

// PathNode is one folder on the way down from a share's root: the crumb a
// share browser shows and the path the server's cache reports for a hit.
export type PathNode = { id: string; name: string }

// ShareSearchHit is one /api/share-cache/search row. The route speaks
// snake_case and names the file file_id; id is filled in when the row is
// mapped for the table.
export type ShareSearchHit = FileItem & {
  share_id: string
  share_title: string
  file_id: string
  path: PathNode[]
}

// stackFromInitialPath turns an entry path into the browser's crumb stack.
// When the root was stepped through (it held one folder), an empty path is
// that folder — there is no level above it to show. Anything else is the
// caller's path as-is: a level is never invented.
export function stackFromInitialPath(path: PathNode[], skippedRoot: PathNode | null): PathNode[] {
  if (!skippedRoot) return path
  if (path.length === 0) return [skippedRoot]
  return path
}

// relativePathLabel names a row's 位置 relative to the folder on screen: the
// common prefix is dropped by id, so only the folders between here and the
// hit remain. A disjoint path has no common prefix to drop and is shown whole;
// the current folder itself labels nothing.
export function relativePathLabel(path: PathNode[], current: PathNode[]): string {
  if (path.length === 0) return ''
  let shared = 0
  while (shared < path.length && shared < current.length && path[shared].id === current[shared].id) shared++
  if (shared < current.length) return path.map((n) => n.name).join(' › ')
  return path.slice(shared).map((n) => n.name).join(' › ')
}

// openInitialPath is the stack a search hit opens onto: a folder hit enters
// the folder itself, a file hit only opens the folder that holds it.
export function openInitialPath(hit: ShareSearchHit, isFolder: boolean): PathNode[] {
  return isFolder ? [...hit.path, { id: hit.file_id, name: hit.name }] : hit.path
}

// openLocationPath is what 打开所在位置 lands on for any hit: a folder hit
// opens the folder itself, a file hit opens the folder that holds it. This is
// the location action's own semantics and stays separate from the file
// double-click rule (video play / image preview / none).
export function openLocationPath(hit: ShareSearchHit): PathNode[] {
  return openInitialPath(hit, isFolder(hit))
}

// ShareSearchPayload is one /api/share-cache/search page. total counts every
// match; truncated says the limit cut the rows short. total_at_least marks a
// bounded short-word search, where the server stops at 500 and total is a
// lower bound ("500+"), not an exact count. local_total (single-share searches
// only) counts the matches directly in the searched folder.
export type ShareSearchPayload = {
  items: ShareSearchHit[]
  total: number
  truncated: boolean
  total_at_least?: boolean
  local_total?: number
}

// searchResultNote returns the counts for the "showing first X of N" line when
// a search page was capped. A complete page that returned every match needs no
// note, so null means there is nothing to add. totalAtLeast says the server's
// bounded short-word search stopped at its cap, so the total is a floor.
export function searchResultNote(
  page: { total?: number; truncated?: boolean; total_at_least?: boolean } | null,
  shown: number,
): { shown: number; total: number; totalAtLeast: boolean } | null {
  if (!page) return null
  const total = page.total ?? shown
  if (!page.truncated && shown >= total) return null
  return { shown, total, totalAtLeast: page.total_at_least === true }
}

// searchShowsOnlyDescendants reports that the current folder itself has no
// match and every shown row came from a subfolder. Only then does "本层无匹配"
// add something the table does not already say.
export function searchShowsOnlyDescendants(
  page: { total?: number; local_total?: number } | null,
): boolean {
  return Boolean(page && page.total !== undefined && page.total > 0 && page.local_total === 0)
}

// groupHitsByShare splits search hits by the share that holds them, keeping
// the order shares first appeared in. A home search spans every favourite, so
// a share-scoped action (转存, 收藏视频) runs once per group.
export function groupHitsByShare(hits: ShareSearchHit[]): Map<string, ShareSearchHit[]> {
  const groups = new Map<string, ShareSearchHit[]>()
  for (const hit of hits) {
    const bucket = groups.get(hit.share_id)
    if (bucket) bucket.push(hit)
    else groups.set(hit.share_id, [hit])
  }
  return groups
}

// imageWindow narrows the rows an overlay may cycle through to their images,
// keeping the order they were shown in, and locates the row it should open on.
// index -1 means the start row is not among the images (or no longer there):
// the viewer reports that instead of guessing a picture.
export function imageWindow(items: FileItem[], startID: string): { items: FileItem[]; index: number } {
  const images = items.filter(isImage)
  return { items: images, index: images.findIndex((f) => f.id === startID) }
}
