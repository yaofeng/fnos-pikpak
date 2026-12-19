import { readFileSync } from 'node:fs'
import { describe, expect, test } from 'vitest'

const css = readFileSync(new URL('./index.css', import.meta.url), 'utf8')

function ruleBody(selector: string): string {
  const clean = css.replace(/\/\*[\s\S]*?\*\//g, '')
  const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
  const match = clean.match(new RegExp(`(?:^|\\})\\s*${escaped}\\s*\\{([^}]*)\\}`))
  expect(match, `missing CSS rule: ${selector}`).not.toBeNull()
  return match![1]
}

describe('toast stack pointer events', () => {
  test('连续 toast 之间的空隙不拦截点击，单条 toast 仍可交互', () => {
    // Two stacked toasts span the top-right toolbar: if the .toasts container
    // itself receives pointer events, its box (including the gaps between
    // cards) blocks buttons underneath such as 清空回收站. Only each toast card
    // should opt back into pointer events for its 详情/close buttons.
    expect(ruleBody('.toasts')).toMatch(/pointer-events\s*:\s*none/)
    expect(ruleBody('.toast')).toMatch(/pointer-events\s*:\s*auto/)
  })
})