import { describe, expect, test } from 'vitest'
import { hoverCardPosition, pointerHoverCardPosition } from './hoverCard'

describe('hoverCardPosition', () => {
  test('优先出现在条目右侧并垂直居中', () => {
    expect(
      hoverCardPosition(
        { left: 100, top: 200, right: 300, bottom: 240, width: 200, height: 40 },
        { width: 1200, height: 800 },
        { width: 320, height: 150 },
      ),
    ).toEqual({ left: 312, top: 145 })
  })
  test('右侧放不下时翻到左侧', () => {
    expect(
      hoverCardPosition(
        { left: 900, top: 100, right: 1100, bottom: 140, width: 200, height: 40 },
        { width: 1200, height: 800 },
        { width: 320, height: 150 },
      ),
    ).toEqual({ left: 568, top: 45 })
  })
  test('窄屏夹在视口内，不产生负坐标', () => {
    const got = hoverCardPosition(
      { left: 0, top: 100, right: 300, bottom: 140, width: 300, height: 40 },
      { width: 360, height: 640 },
      { width: 320, height: 150 },
    )
    expect(got.left).toBe(8)
    expect(got.top).toBeGreaterThanOrEqual(8)
  })
  test('底部越界时向上夹住', () => {
    const got = hoverCardPosition(
      { left: 100, top: 700, right: 300, bottom: 740, width: 200, height: 40 },
      { width: 1200, height: 800 },
      { width: 320, height: 150 },
    )
    expect(got.top).toBe(642)
  })
})

describe('pointerHoverCardPosition', () => {
  const card = { width: 450, height: 170 }

  test('左上角对齐指针当前位置', () => {
    expect(pointerHoverCardPosition({ x: 100, y: 120 }, { width: 1200, height: 800 }, card)).toEqual({
      left: 100,
      top: 120,
    })
  })

  test('右侧放不下时向左收，右缘对齐指针', () => {
    expect(pointerHoverCardPosition({ x: 1000, y: 120 }, { width: 1200, height: 800 }, card)).toEqual({
      left: 550,
      top: 120,
    })
  })

  test('下方放不下时向上收，下缘对齐指针', () => {
    expect(pointerHoverCardPosition({ x: 100, y: 700 }, { width: 1200, height: 800 }, card)).toEqual({
      left: 100,
      top: 530,
    })
  })

  test('右下都放不下时同时向左上收，仍留安全边距', () => {
    const got = pointerHoverCardPosition({ x: 1190, y: 790 }, { width: 1200, height: 800 }, card)
    expect(got).toEqual({ left: 740, top: 620 })
    expect(got.left + card.width).toBeLessThanOrEqual(1200 - 8)
    expect(got.top + card.height).toBeLessThanOrEqual(800 - 8)
  })

  test('靠近左上边缘时夹到安全边距', () => {
    expect(pointerHoverCardPosition({ x: 2, y: 3 }, { width: 1200, height: 800 }, card)).toEqual({
      left: 8,
      top: 8,
    })
  })

  test('窄屏夹在视口内，不产生负坐标', () => {
    const got = pointerHoverCardPosition({ x: 350, y: 600 }, { width: 360, height: 640 }, card)
    expect(got.left).toBe(8)
    expect(got.top).toBe(430)
  })
})