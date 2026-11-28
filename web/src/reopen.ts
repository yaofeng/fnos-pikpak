// React re-shows an <Activity> by remounting it, so every effect inside runs
// again even when the work behind it (opening a player, loading a folder) is
// already done. These helpers give those effects a cheap memory: build a key
// from the arguments, and skip the run when the key matches the one from last
// time. A first-ever run (no last key yet) never skips.
export function reopenKey(parts: Array<string | number | undefined>): string {
  return parts.map((part) => (part === undefined ? '' : String(part))).join('|')
}

export function shouldSkipReopen(lastKey: string | null | undefined, nextKey: string): boolean {
  return lastKey === nextKey
}
