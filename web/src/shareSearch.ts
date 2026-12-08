import { isImage, type FileItem } from './files'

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

// imageWindow narrows the rows an overlay may cycle through to their images,
// keeping the order they were shown in, and locates the row it should open on.
// index -1 means the start row is not among the images (or no longer there):
// the viewer reports that instead of guessing a picture.
export function imageWindow(items: FileItem[], startID: string): { items: FileItem[]; index: number } {
  const images = items.filter(isImage)
  return { items: images, index: images.findIndex((f) => f.id === startID) }
}
