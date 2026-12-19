import { readFileSync } from 'node:fs'
import { describe, expect, test } from 'vitest'

const css = readFileSync(new URL('./index.css', import.meta.url), 'utf8').replace(/\/\*[\s\S]*?\*\//g, '')

type CssRule = { selectors: string[]; body: string }

// Leaf rules, including the ones nested inside @media blocks: the media
// prelude itself never matches because a `{` follows its selector list.
const rules: CssRule[] = [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)].map((match) => ({
  selectors: match[1].split(',').map((selector) => selector.trim().replace(/\s+/g, ' ')),
  body: match[2],
}))

function expectRule(selector: string, property: RegExp) {
  const bodies = rules.filter((rule) => rule.selectors.includes(selector)).map((rule) => rule.body)
  expect(bodies.length, `missing CSS rule: ${selector}`).toBeGreaterThan(0)
  expect(
    bodies.some((body) => property.test(body)),
    `${selector} should match ${property}`,
  ).toBe(true)
}

describe('macOS hidden titlebar layout', () => {
  test('sidebar brand leaves room for the native traffic lights and drags the window', () => {
    expectRule('.mac-titlebar .sidebar', /padding-top\s*:\s*14px/)
    expectRule('.mac-titlebar .brand', /padding\s*:[^;]*80px/)
    expectRule('.mac-titlebar .brand', /--wails-draggable\s*:\s*drag/)
    expectRule('.mac-titlebar .brand', /font-size\s*:\s*20px/)
    expectRule('.mac-titlebar .brand img', /width\s*:\s*27px/)
  })

  test('content extends to the top edge and the toolbar is tightened', () => {
    expectRule('.mac-titlebar .page', /--page-top\s*:\s*10px/)
    expectRule('.mac-titlebar .fm-nav', /margin-bottom\s*:\s*22px/)
    expectRule('.mac-titlebar .fm-actions', /padding-bottom\s*:\s*16px/)
  })

  test('files toolbar keeps a draggable gap between refresh and search', () => {
    expectRule('.titlebar-drag-gap', /display\s*:\s*none/)
    expectRule('.mac-titlebar .titlebar-drag-gap', /display\s*:\s*block/)
    expectRule('.mac-titlebar .titlebar-drag-gap', /flex\s*:\s*1/)
    expectRule('.mac-titlebar .titlebar-drag-gap', /--wails-draggable\s*:\s*drag/)
  })

  test('horizontal navigation reserves ~88px for traffic lights on the left', () => {
    expectRule('.mac-titlebar .sidebar', /padding\s*:\s*4px 8px 4px 88px/)
    expectRule('.mac-titlebar .page', /--page-top\s*:\s*16px/)
  })

  test('the 960px minimum window keeps the sidebar with compact toolbar sizing', () => {
    expectRule('.page', /--page-side\s*:\s*24px/)
    expectRule('.fm-search', /width\s*:\s*180px/)
    expectRule('.crumb.current', /font-size\s*:\s*20px/)
    expectRule('.mac-titlebar .fm-nav', /margin-bottom\s*:\s*16px/)
    expectRule('.fm-actions', /gap\s*:\s*6px/)
    expectRule('.fm-actions button', /padding\s*:\s*7px 7px/)
    expectRule('.fm-actions button', /gap\s*:\s*4px/)
  })

  test('connect screen background can drag; the form card opts out', () => {
    expectRule('.mac-titlebar .desktop-connect', /--wails-draggable\s*:\s*drag/)
    expectRule('.mac-titlebar .desktop-connect-card', /--wails-draggable\s*:\s*no-drag/)
    expectRule('.mac-titlebar .desktop-loading', /padding\s*:\s*60px 24px 24px/)
  })
})