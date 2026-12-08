# 全网搜索吸顶与 小屏大图标两列 设计

日期：2026-12-08　|　状态：待批准　|　范围：web 前端

## 意图

两处小屏/滚动体验修正，均只改前端：

1. **全网搜索吸顶**：结果向下滚动、搜索框到达可视区域顶部后固定住；固定时在搜索框下方加一条阴影，与滚动中的结果分开。
2. **小屏大图标每行两个**：视频收藏夹与我的文件在手机上使用大图标视图时，如果一行排不下两个，自动缩小图标，保证至少两个。

## 现状

- 搜索页的滚动容器是 `.search-page:not(.viewer)`（`web/src/index.css:1573`），`Search.tsx` 里的 `form.se-logo-form`（Logo + 搜索框）在正常流里，随内容滚走。
- `.file-grid` 的列宽是 `minmax(calc(112px * var(--tile-scale, 1)), 1fr)`（`web/src/index.css:591`）。`--tile-scale` 由设置「大图标尺寸」决定：small=1、medium=1.5、large=2，挂在 `:root[data-tile-size]`。
- medium/large 下两列最少需要 340px / 452px 内容宽；手机 360px 宽减去页面 32px 内边距只有 328px，`auto-fill` 只排一列。
- `Files.tsx` 与 `VideoFavorites.tsx` 都用 `FileGrid`，`ShareBrowser` 的图标视图也复用它。

## 方案与取舍

### 小屏大图标

- **A（选定）：把每列最小宽压到容器的一半以内，图标随列宽连续收缩。**
  `minmax(min(calc(112px * var(--tile-scale, 1)), 45%), 1fr)`：任何宽度下 `auto-fill` 都至少排两列；列宽宽裕时仍按用户设置的大图标尺寸排，不浪费空间。
  图标和缩略图用 `min(设定尺寸, 单元格尺寸)` 连续收缩（`svg` 72cqw、缩略图 100cqw，高度按比例），不是整档跳变。
- B 断点降档（≤500px 降 1.5、≤372px 降 1）：图标会跳变，手机上永远用不了「大」；弃。
- C 小屏强制 `repeat(2, 1fr)`：「小图标」设置下也浪费横向空间；弃。

### 搜索吸顶

- **A（选定）：整个 `se-logo-form` 吸顶。**
  `position: sticky; top: 0`，不透明背景；结果页 Logo 已缩到 24px，占高小。用 1px 哨兵 + `IntersectionObserver`（根为 `.search-page`）判断是否已吸顶，只在吸顶时加阴影。
- B 只让输入框吸顶：需把输入框移出 `<form>` 或改结构，收益只是少 24px，弃。
- C 永远显示阴影：未吸顶时多一条线，弃。

## 详细行为

### 搜索页（`Search.tsx` + `index.css`）

- `.se-logo-form`：`position: sticky; top: 0; z-index: 3; background: var(--bg)`；`padding-top: 8px` 让吸顶时上方留 8px（哨兵用负 margin 抵消，静止时布局不变）。
- 表单前放 1px 哨兵；`IntersectionObserver` 以 `.search-page` 为 `root`，哨兵离开顶部即 `pinned=true`；吸顶层加 `box-shadow`（向下、轻）。
- 打开内嵌标签页时引擎区被 `Activity` 隐藏；哨兵随之离开可视区，切回后观察器重新测量，阴影状态以实际滚动位置为准。

### 图标视图（`index.css`，仅 CSS）

```css
.file-grid {
  grid-template-columns: repeat(auto-fill, minmax(min(calc(112px * var(--tile-scale, 1)), 45%), 1fr));
}
.tile { container-type: inline-size; }
.tile-icon svg { width: min(calc(56px * var(--tile-scale, 1)), 72cqw); height: auto; }
.tile-thumb { width: min(calc(96px * var(--tile-scale, 1)), 100cqw); height: auto; aspect-ratio: 96 / 60; }
```

- 桌面正常宽度下 `min()` 取设定尺寸，与现状完全一致。
- 手机大图标：两列各约 45% 宽，图标/缩略图按单元格宽度收缩，图标不会被裁切；`.tile-icon` 保持自动宽度，角标仍贴住图标。
- 不改设置项，不改 `FileGrid` 的 DOM，不改文案。

## 非目标

- 不改表格视图、不改分享收藏夹列表。
- 不改「大图标尺寸」设置的语义与存储。
- 不改搜索后端、分页与加载更多逻辑。

## 验证

- `npm run build`（tsc + vite）、`npm test`、`npm run lint`。
- 纯 CSS + 观察器，无新增纯逻辑，不新增单测。
- 手动检查：360px 宽下大图标两列；滚动搜索结果时搜索框吸顶、阴影出现、回到顶部阴影消失；打开/切回内嵌标签页后状态正确。