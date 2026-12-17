export type FSItem = { name: string; is_dir: boolean; size: number; modified?: string }

function cleanPath(path: string): string {
  let p = path.trim()
  if (!p.startsWith('/')) p = '/' + p
  p = p.replace(/\/+/g, '/')
  if (p.length > 1) p = p.replace(/\/+$/, '')
  return p
}

export function parentOf(path: string): string | null {
  const p = cleanPath(path)
  if (p === '/') return null
  const idx = p.lastIndexOf('/')
  return idx <= 0 ? '/' : p.slice(0, idx)
}

export function joinServerPath(dir: string, name: string): string {
  const d = cleanPath(dir)
  const n = name.replace(/^\/+/, '')
  if (d === '/') return '/' + n
  return d + '/' + n
}

export function sortBrowserEntries(items: FSItem[]): FSItem[] {
  return [...items].sort((a, b) => {
    if (a.is_dir !== b.is_dir) return a.is_dir ? -1 : 1
    const an = a.name.toLowerCase()
    const bn = b.name.toLowerCase()
    if (an < bn) return -1
    if (an > bn) return 1
    if (a.name < b.name) return -1
    if (a.name > b.name) return 1
    return 0
  })
}

export function togglePicked(picked: string[], path: string): string[] {
  return picked.includes(path) ? picked.filter((p) => p !== path) : [...picked, path]
}