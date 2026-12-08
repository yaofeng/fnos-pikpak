# 搜索吸顶与大图标两列 实现计划

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 全网搜索结果滚动时让搜索框吸顶并加阴影；视频收藏夹/我的文件在大图标视图的小屏上保证每行至少两个图标。

**Architecture:** 纯前端改动。图标视图只改 `index.css`，用 `min()` 把每列最小宽压到容器 45% 以内，并让图标/缩略图按单元格百分比连续收缩。搜索页在 `Search.tsx` 里加 1px 哨兵 + `IntersectionObserver`，吸顶时给 `.se-logo-form` 加 `pinned` 类显示阴影；CSS 负责 `position: sticky`、背景与阴影。

**Tech Stack:** React 19 + TypeScript + Vite、原生 CSS、`IntersectionObserver`、vitest（既有单测）、ego-browser 做视觉验收。

**Spec:** `docs/superpowers/specs/2026-12-08-search-sticky-and-tile-grid-design.md`

## Global Constraints

- 只改 `web/src/index.css` 与 `web/src/pages/Search.tsx`；临时预览文件验收后删除，不提交。
- 不新增依赖，不改后端、不改 i18n 文案、不改 `FileGrid` 的 DOM。
- 桌面正常宽度下，图标尺寸与列数必须与改动前一致（`min()` 取用户设定值）。
- 不改「大图标尺寸」设置（small=1 / medium=1.5 / large=2）的语义与存储。
- 每个任务结束必须 `npm run build`、`npm test`、`npm run lint` 通过。
- 本计划不构建 `.fpk`，因此没有需要复制到 `remote/fn-private` 的产物。

## Review Focus

1. 360px 手机宽、大图标：必须两列；图标与缩略图不得溢出或裁切；页面不得横向滚动。
2. 桌面/宽屏：`min()` 必须取用户设定尺寸，列数与图标大小与改动前一致。
3. 吸顶边界：未到顶不显示阴影；到顶显示；滚回顶部阴影消失；吸顶时结果从搜索框下方滚过，不得透出。
4. 引擎区隐藏再显示（内嵌标签页切换同效）：阴影状态跟随真实滚动位置，不能停在错误状态。
5. 320px 极窄屏与 medium 档：仍两列，图标之间不重叠。

以上每一条都在对应任务的浏览器验收步骤里固定住。

---

## 文件结构

- `web/src/index.css`
  - `.file-grid`：列最小宽加 `min(..., 45%)`。
  - `.tile-icon` / `.tile-icon svg` / `.tile-thumb`：宽度改为随单元格收缩，高度按比例。
  - `.se-pin-mark`：1px 哨兵（新）。
  - `.se-logo-form`：sticky、不透明白底、顶部留白。
  - `.se-logo-form.pinned`：吸顶阴影。
- `web/src/pages/Search.tsx`
  - `pageRef`、哨兵 ref、`pinned` state，以及观察哨兵的 effect。
  - 哨兵节点与表单的 `pinned` 类名。
- 临时验收文件（不提交）：
  - `web/preview-tiles.html`：图标网格静态预览。
  - `web/preview-search.html` + `web/src/previewSearch.tsx`：真实 `Search` 组件 + fetch 打桩。

---

### Task 1: 小屏大图标保证两列

**Files:**
- Modify: `web/src/index.css:591-678`
- Temporary: `web/preview-tiles.html`（验收后删除）

**Interfaces:**
- Produces: `.file-grid` 在任意容器宽度下至少两列；`.tile-icon svg` 与 `.tile-thumb` 不会超过单元格内容宽度。

- [ ] **Step 1: 写临时预览并确认现状失败**

创建 `web/preview-tiles.html`，`<html data-tile-size="large">`，引入 `/src/index.css`，内容：

```html
<div class="app" style="grid-template-columns: 1fr">
  <div class="page" style="height: 100vh">
    <div class="file-grid" id="grid">
      <!-- 6 个 .tile；每个含 .tile-icon > svg[width=56][height=56][viewBox="0 0 24 24"]，
           一个 .tile 里放 <img class="tile-thumb" src="data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+/p9sAAAAASUVORK5CYII=">，
           其余用 .tile-label > .tile-name 文本 -->
    </div>
  </div>
</div>
```

启动：`cd web && npm run dev -- --port 5174`（后台）。用 ego-browser 打开 `http://127.0.0.1:5174/preview-tiles.html`，视口 360×800，执行：

```js
const grid = document.getElementById('grid')
return {
  cols: getComputedStyle(grid).gridTemplateColumns.split(' ').length,
  overflow: document.documentElement.scrollWidth > window.innerWidth,
}
```

预期（改动前）：`cols === 1`，即大图标在 360px 下排成一列。再在 1280×800 记录 `cols` 作为桌面基准值。

- [ ] **Step 2: 修改图标视图 CSS**

`web/src/index.css` 中：

```css
.file-grid {
  display: grid;
  /* 45% guarantees two columns in any width; the scaled size wins when it fits. */
  grid-template-columns: repeat(
    auto-fill,
    minmax(min(calc(112px * var(--tile-scale, 1)), 45%), 1fr)
  );
  gap: 4px;
  padding: 4px 0;
}
```

`.tile` 增加一行（让 `cqw` 相对单元格内容宽解析，同时保持 `.tile-icon` 自动宽度，徽标/大小仍贴住图标本身）：

```css
container-type: inline-size;
```

替换 `svg` 尺寸与缩略图规则：

```css
.tile-icon svg {
  width: min(calc(56px * var(--tile-scale, 1)), 72cqw);
  height: auto;
}

.tile-thumb {
  width: min(calc(96px * var(--tile-scale, 1)), 100cqw);
  height: auto;
  aspect-ratio: 96 / 60;
  object-fit: cover;
  border-radius: 6px;
}
```

`.tile-icon` 的宽度保持 `auto`：它由实际图标/缩略图撑开，`.tile-badge`（左下）和 `.tile-size`（右下）才继续贴着图标，而不是贴到整格边缘。

- [ ] **Step 3: 用浏览器验收，覆盖 Review Focus 1、2、5**

刷新预览页：

- 360×800、large：`cols === 2`；6 个 tile 的 `top` 只有 3 个不同值；`document.documentElement.scrollWidth <= 360`；缩略图 `getBoundingClientRect().width <= 所在 tile 内容宽度`；`svg` 的 `height === width`。
- 320×800、large：`cols === 2`，无横向滚动。
- 360×800、medium（`document.documentElement.dataset.tileSize='medium'`）：`cols === 2`。
- 1280×800、large：`cols` 必须等于 Step 1 记录的桌面基准值。

任何一项不符，先修 CSS 再继续。

- [ ] **Step 4: 删除预览并跑检查**

```bash
rm web/preview-tiles.html
cd web && npm run build && npm test && npm run lint
```

预期：三个命令全部成功（build 无 TS 错误，test 全绿，lint 无输出）。

- [ ] **Step 5: 提交**

```bash
git add web/src/index.css
git commit -m "$(cat <<'EOF'
fix(web): fit two large tiles per row on narrow screens

Co-Authored-By: Claude Code <noreply@anthropic.com>
EOF
)"
```

---

### Task 2: 搜索框吸顶与阴影

**Files:**
- Modify: `web/src/pages/Search.tsx:1-60,249-320`
- Modify: `web/src/index.css:1850-1875`
- Temporary: `web/preview-search.html`、`web/src/previewSearch.tsx`（验收后删除）

**Interfaces:**
- Consumes: Task 1 无依赖。
- Produces: `.se-logo-form.pinned` 类只在哨兵离开滚动容器顶部时出现；`.se-pin-mark` 是 1px 的观察目标。

- [ ] **Step 1: 写临时搜索预览并确认现状失败**

创建 `web/preview-search.html`：

```html
<!doctype html>
<html lang="zh-CN">
  <head><meta charset="utf-8" /><title>search preview</title></head>
  <body><div id="root"></div><script type="module" src="/src/previewSearch.tsx"></script></body>
</html>
```

创建 `web/src/previewSearch.tsx`：引入 `./index.css`、`Search`、`MemoryRouter`、`createRoot`；先给 `window.fetch` 打桩——URL 含 `web-search` 且 `page=1` 时返回：

```ts
new Response(JSON.stringify({
  query: 'preview',
  page: 1,
  raw: 12,
  scope: 'share',
  items: Array.from({ length: 12 }, (_, i) => ({
    title: `Preview result ${i}`,
    url: `https://mypikpak.com/s/VN${i}`,
    snippet: 'preview snippet',
    share: false,
  })),
}), { status: 200, headers: { 'Content-Type': 'application/json' } })
```

`page` 大于 1 时返回同样结构但 `items: []`。然后渲染：

```tsx
createRoot(document.getElementById('root')!).render(
  <MemoryRouter initialEntries={['/search']}>
    <div className="app" style={{ gridTemplateColumns: '1fr' }}>
      <main className="page page-fill"><Search /></main>
    </div>
  </MemoryRouter>,
)
```

Vite 5174 预览页打开 `http://127.0.0.1:5174/preview-search.html`，视口 390×700。填入关键词并提交：

```js
const input = document.querySelector('.se-field input')
const set = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set
set.call(input, 'preview')
input.dispatchEvent(new Event('input', { bubbles: true }))
document.querySelector('.se-field button').click()
```

等到 `.se-results li` 出现后，把 `.search-page` 的 `scrollTop` 设为 400，执行：

```js
const form = document.querySelector('.se-logo-form')
const page = document.querySelector('.search-page')
return {
  pinned: form.classList.contains('pinned'),
  delta: form.getBoundingClientRect().top - page.getBoundingClientRect().top,
  shadow: getComputedStyle(form).boxShadow,
}
```

预期（改动前）：`pinned === false`，`delta < 0`（表单已随内容滚走）。

- [ ] **Step 2: 在 `Search.tsx` 增加吸顶状态**

在组件内的 ref/state 区域加入：

```tsx
const pageRef = useRef<HTMLElement | null>(null)
const pinMark = useRef<HTMLDivElement | null>(null)
const [pinned, setPinned] = useState(false)
```

在现有 timer 类 effect 之后加入：

```tsx
// The search box pins once its place scrolls above the result list. A
// one-pixel mark just before the form leaves the scrollport at the same
// moment the form starts sticking; hiding the engine's Activity makes the
// mark report out of view and re-measures when it returns.
useEffect(() => {
  const root = pageRef.current
  const mark = pinMark.current
  if (!root || !mark) return
  const observer = new IntersectionObserver(
    (entries) => setPinned(!entries.some((entry) => entry.isIntersecting)),
    { root },
  )
  observer.observe(mark)
  return () => observer.disconnect()
}, [])
```

给 `<section>` 加 `ref={pageRef}`。在 `.search-engine` 内、`<form>` 之前加入哨兵，并给表单加条件类名：

```tsx
<div ref={pinMark} className="se-pin-mark" aria-hidden="true" />
<form className={pinned ? 'se-logo-form pinned' : 'se-logo-form'} onSubmit={(e) => void run(e)}>
```

- [ ] **Step 3: 修改搜索页 CSS**

`web/src/index.css` 中，`.se-logo-form` 增加：

```css
position: sticky;
top: 0;
z-index: 3;
padding-top: 8px;
background: var(--bg);
```

新增规则：

```css
/* Invisible geometry marker: it leaves the scrollport exactly when the
   sticky form reaches the top, which is when the shadow should appear. */
.se-pin-mark {
  height: 1px;
  margin-top: -8px;
  margin-bottom: -1px;
}

.se-logo-form.pinned {
  box-shadow: 0 6px 14px -10px rgba(15, 23, 42, 0.35);
}
```

- [ ] **Step 4: 用浏览器验收，覆盖 Review Focus 3、4**

刷新预览、重新提交关键词，然后：

- 滚到 400：`pinned === true`，`delta` 在 `[-1, 1]` 内，`shadow !== 'none'`，`getComputedStyle(form).backgroundColor` 不是全透明。
- 滚回 0：`pinned === false`，`shadow === 'none'`。
- 在 400 处把 `.search-engine` 的 `style.display` 设为 `'none'`，等一帧再恢复：`pinned` 仍为 `true`。
- 在 0 处同样隐藏再恢复：`pinned` 为 `false`。
- 目测：吸顶时结果从搜索框下方滚过，不从搜索框背后透出。

- [ ] **Step 5: 删除预览并跑检查**

```bash
rm web/preview-search.html web/src/previewSearch.tsx
cd web && npm run build && npm test && npm run lint
```

预期：三个命令全部成功。

- [ ] **Step 6: 提交**

```bash
git add web/src/pages/Search.tsx web/src/index.css
git commit -m "$(cat <<'EOF'
feat(web): pin the search box while results scroll

Co-Authored-By: Claude Code <noreply@anthropic.com>
EOF
)"
```

---

## 最终检查

- [ ] `git status` 只显示两个源文件与设计/计划文档的改动，没有临时预览文件。
- [ ] `cd web && npm run build && npm test && npm run lint` 仍全部通过。
- [ ] 对照 Review Focus 五条，确认每条都在对应任务的验收步骤里实际执行过。