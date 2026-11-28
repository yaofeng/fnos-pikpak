# 2.1.2 目录缓存 + 标签保活 + 通知中心 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 实现 2.1.2 三件套：目录列表持久缓存（24h 后台刷新）、全网搜索标签 Activity 保活、错误/提示统一为右上角通知中心（5s 浮窗 + 历史面板）。

**Architecture:** 纯前端 `web/src`：新模块 `dirCache.ts`（localStorage + LRU + TTL）替换 Files 的 listCache 用法并接入 ShareBrowser；新模块 `reopen.ts` 提供"已加载守卫"纯函数供 ShareBrowser/Player 的 effect 防 Activity 重见重跑；`toast.ts` 扩展为"活动浮窗 + 历史消息"双队列，`MessageCenter` 全局挂载。后端零改动。

**Tech Stack:** React 19.3（`<Activity>`）、TypeScript、Vite、vitest（node 环境，无 DOM 测试）、oxlint。

**Spec:** `docs/superpowers/specs/2026-11-28-dir-cache-and-notification-center-design.md`（本计划从 spec 出发，执行者两份都要读）

## Global Constraints

- 后端零改动：全程 `go test ./...` 保持全绿。
- 不新增任何 npm 依赖；不引入 DOM 测试（vitest 为 node 环境，组件行为靠冒烟清单，见 spec「测试与验证」）。
- 数值常量（spec 定死）：目录缓存上限 **300**、新鲜窗口 **24h = 24*60*60*1000**、消息历史上限 **200**、活动浮窗上限 **5**、浮窗自动关闭 **5s = 5000**（原 8000 改掉）、浮窗出场动画 ~200ms / 入场 ~300ms（具体曲线 builder 定）；localStorage 键前缀 **`pikpak-dircache:v1:`**。
- i18n 键 `zh-CN` 与 `en` 必须同时给（`Entry` 类型强制）；新键见 Task 5。
- 每个任务结束提交，Conventional Commits 风格，结尾加：
  `Co-Authored-By: Claude Code <noreply@anthropic.com>`
- 验证命令（web/ 目录下）：`npm test`、`npm run lint`、`npx tsc -b`；仓库根 `go test ./...`。

## Review Focus

1. **localStorage 脏数据**（JSON 损坏、别的应用写的键）：读取必须返回未命中并清掉坏条目，绝不能抛错打断浏览 → Task 1 损坏条目测试。
2. **localStorage 配额超限**：写入失败要逐条淘汰最旧直到成功，最终放弃也只是"不缓存"，功能不受影响 → Task 1 配额测试。
3. **轮询页高频重复失败**（每 2–8s 同文案）：历史必须刷新原条目（时间 + ×n）而非堆 duplicates，已读的重新变未读 → Task 3 测试。
4. **后台刷新 / 带码分享会话重校验在途时用户已导航**：完成时不得把用户拽回根目录、不得清掉用户正在看的列表（Files 靠 reqId 守卫复用；ShareBrowser revalidate 靠发起时的 stack 深度比对）→ Task 7 Step 4b 的导航比对实现 + Task 11 冒烟项「在途刷新时导航不被回拽」。
5. **24h 边界**：`savedAt + 24h - 1` 为新鲜（零请求），`savedAt + 24h` 为过期（后台刷新）→ Task 1 TTL 边界测试。

---

### Task 1: dirCache 模块（持久目录缓存）

**Files:**
- Create: `web/src/dirCache.ts`
- Test: `web/src/dirCache.test.ts`

**Interfaces:**
- Consumes: 无（自包含；存储与时钟可注入）。
- Produces（后续 Task 6/7 依赖，签名逐字）:
  - `configureDirCache(opts?: { storage?: Storage; now?: () => number; limit?: number }): void` — 无参调用恢复默认（`window.localStorage`、`Date.now`、300）。
  - `type DirEntry<V> = { value: V; savedAt: number; touchedAt: number }`
  - `readDir<V>(key: string): { entry: DirEntry<V>; fresh: boolean } | null` — 命中即触碰（touchedAt=now）；`fresh = now() - savedAt < 24h`；JSON 损坏条目删除并返回 null。
  - `writeDir<V>(key: string, value: V): void` — 写入 savedAt=touchedAt=now；超 limit 淘汰 touchedAt 最小者；`setItem` 抛异常（配额）时同样逐条淘汰最旧直到成功，存储清空仍失败则静默放弃。
  - `dropDir(key: string): void`、`dropPrefix(prefix: string): void`、`dropAll(): void`
  - 存储键形：`pikpak-dircache:v1:${encodeURIComponent(key)}`，条目 JSON `{value, savedAt, touchedAt}`。键枚举走 `storage.length`/`storage.key(i)` 前缀过滤，不动他人键。

- [ ] **Step 1: 写失败测试** `web/src/dirCache.test.ts`，`beforeEach` 里 `configureDirCache()` 复位并注入内存 Storage 桩（实现 `getItem/setItem/removeItem/length/key(i)` 五个成员的最小对象）与 `now` 桩。用例：
  - `writes and reads back a value` — writeDir('files:a', {items:[1]}) 后 readDir 命中、fresh===true、底层键带 `pikpak-dircache:v1:` 前缀。
  - `marks entries stale after 24h` — 写于 t0，把 now 拨到 t0+24h-1 读 → fresh true；拨到 t0+24h 读 → fresh false（Review Focus 5）。
  - `evicts the least recently touched beyond the limit` — limit=2：写 a、读 a、写 b、写 c → 存留 a、c。
  - `drops corrupt entries on read` — setItem 写入 `'not json'` 后 readDir 返回 null 且该键被删除。
  - `degrades gracefully on quota errors` — setItem 桩在条目数将超过 1 时抛 `QuotaExceededError`：写 a 成功后写 b → a 被淘汰、b 写入成功；让桩无条件抛错 → writeDir 静默返回不抛（Review Focus 2）。
  - `dropPrefix / dropDir / dropAll leave foreign keys alone` — 混入非前缀键 `'other'`，各操作后 `'other'` 仍在。
- [ ] **Step 2: 跑测试确认失败** — `cd web && npx vitest run src/dirCache.test.ts`；期望 FAIL（模块不存在）。
- [ ] **Step 3: 实现 `dirCache.ts`** — 按上述签名与键形；实现要点：读路径 JSON.parse 包 try/catch；写路径先写目标键、随后按 limit 淘汰；配额降级复用同一淘汰循环。
- [ ] **Step 4: 跑测试确认通过** — 同 Step 2 命令，期望 PASS；再 `npm test` 全绿。
- [ ] **Step 5: Commit** — `feat(web): persistent directory cache with 24h TTL and LRU`

### Task 2: reopen 守卫模块

**Files:**
- Create: `web/src/reopen.ts`
- Test: `web/src/reopen.test.ts`

**Interfaces:**
- Consumes: 无。
- Produces（Task 7/8 依赖）:
  - `reopenKey(parts: Array<string | number | undefined>): string` — 以 `|` 连接，`undefined` 记空串。
  - `shouldSkipReopen(lastKey: string | null | undefined, nextKey: string): boolean` — `lastKey === nextKey` 时 true。

- [ ] **Step 1: 写失败测试** `web/src/reopen.test.ts`：`joins parts with | and blank for undefined`（`reopenKey(['a', 1, undefined])` === `'a|1|'`）；`skips only when the key is unchanged`（null→false、'a' vs 'a'→true、'a' vs 'b'→false）。
- [ ] **Step 2: 跑测试确认失败** — `npx vitest run src/reopen.test.ts`，FAIL。
- [ ] **Step 3: 实现 `reopen.ts`**（几行；注释说明用途：Activity 重见时 effect 重跑，用它跳过已完成的打开/加载）。
- [ ] **Step 4: 跑测试确认通过** + `npm test` 全绿。
- [ ] **Step 5: Commit** — `feat(web): reopen guard helpers for Activity effect re-runs`

### Task 3: toast 存储扩展（双队列 + 历史去重）

**Files:**
- Modify: `web/src/toast.ts`
- Test: `web/src/toast.test.ts`

**Interfaces:**
- Consumes: 现有 `notifyError/dismiss/getToasts/subscribeToasts/resetToasts` 语义保持（活动浮窗队列不变）。
- Produces（Task 4/5/9/10 依赖）:
  - `type ToastKind = 'error' | 'ok'`；`Toast` 增加 `kind: ToastKind`。
  - `notify(message: string, kind?: ToastKind, detail?: string): number` — 默认 `'error'`；活动队列沿用现 dedupe（同 message 刷新 newest、更新 detail）；同时写历史。
  - `notifyError(message: string, detail?: string): number` — 保留为 `notify(message,'error',detail)` 别名（api.ts 等现有调用点零改动）。
  - 历史条目 `type Message = { id; message; detail?; kind; at: number; count: number; seen: boolean }`：
    - `getHistory(): Message[]`（旧→新）；`deleteMessage(id)`；`clearMessages()`；`markAllSeen()`；`unreadCount(): number`。
    - 历史去重（Review Focus 3）：`message` 与 `kind` 都相同 → 刷新原条目：`at=now`、`count++`、`seen=false`、`detail = detail ?? 旧`；不同 detail 覆盖为新值仅当本次带 detail。不同 message/kind 正常追加。
    - 历史上限 200：超出淘汰 `at` 最小者。历史 id 与浮窗 id 同一序列。
  - `resetToasts()` 同时清空历史（测试隔离用）。
  - `subscribeToasts` 在任一队列变化时触发（Toaster/MessageCenter 各自重读所需队列）。

- [ ] **Step 1: 追加失败测试** 到 `toast.test.ts`：
  - `notify defaults to error kind and records history` — notify('x') 后 getHistory 1 条、kind 'error'、count 1、seen false、at>0。
  - `repeated messages refresh one history entry and re-flag unread` — markAllSeen 后再 notify 同文案 → 历史 1 条、count 2、seen false、unreadCount 1（Review Focus 3）。
  - `different kinds with the same text are separate entries`。
  - `history keeps the newest 200` — 循环 205 条不同文案 → 长度 200、最旧一条被挤掉。
  - `deleteMessage / clearMessages / markAllSeen behave` — 各断言一次（unreadCount 归零、指定 id 消失、全清）。
  - `resetToasts clears history too`。
  - 现有 4 个用例不动（notifyError 别名兼容）。
- [ ] **Step 2: 跑测试确认失败** — `npx vitest run src/toast.test.ts`。
- [ ] **Step 3: 实现 toast.ts 扩展**（内部 `now = Date.now` 即可，无需注入）。
- [ ] **Step 4: 跑测试确认通过** + `npm test` 全绿。
- [ ] **Step 5: Commit** — `feat(web): toast store gains kind, message history, dedupe and unread count`

### Task 4: Toaster 右上角 + macOS 动效 + 5 秒 + ok 样式

**Files:**
- Modify: `web/src/components/Toaster.tsx`
- Modify: `web/src/index.css`（`.toasts`/`.toast` 区块，约 1254–1283 行）

**Interfaces:**
- Consumes: Task 3 的 `Toast.kind`。
- Produces: Toaster 渲染行为（Task 5 的 CSS 布局依赖：`.toasts` 固定右上、顶部留出 MessageCenter 图标高度）；`.toast.out` 类名供出场动画。

- [ ] **Step 1: 实现**：
  - 自动关闭 8000 → **5000**（Toaster.tsx:16）。
  - 出场动画：本地 `leaving: Set<number>` 状态——dismiss（按钮或 5s 计时）先把 id 标记 leaving 并渲染 `className="toast out"`，200ms 后真正 `dismiss(id)` 移除。
  - 消息样式：`className={toast.kind === 'ok' ? 'toast ok' : 'toast'}`；`.toast.ok` 的边框与 `.toast-message` 颜色走中性/成功色 token（builder 按现有 CSS 变量选，不用错误红）；"详情/关闭"按钮保留。
- [ ] **Step 2: CSS**：`.toasts` 改 `top: 52px; right: 16px;`（去掉 bottom）；新增 `@keyframes toast-in`（自右侧 ~16px 滑入 + 淡入，~300ms ease-out）绑到 `.toast`；`@keyframes toast-out`（反向，~200ms）绑到 `.toast.out`。
- [ ] **Step 3: 验证** — `npx tsc -b && npm run lint && npm test` 全绿；`npm run dev` 手动核对：浮窗出现在右上角、滑入滑出、5s 自动关、错误红/成功中性。
- [ ] **Step 4: Commit** — `feat(web): macOS-style top-right toasts with 5s auto-close`

### Task 5: MessageCenter 消息中心（图标 + 历史面板）

**Files:**
- Create: `web/src/components/MessageCenter.tsx`
- Modify: `web/src/components/icons.tsx`（新增 `BellIcon`，风格随现有图标）
- Modify: `web/src/App.tsx`（`<MessageCenter />` 挂在 `<Toaster />` 旁，约 457 行）
- Modify: `web/src/i18n.ts`（新键：`'msg.title'` 消息/Messages、`'msg.empty'` 暂无消息/No messages、`'msg.clear'` 清空列表/Clear all）
- Modify: `web/src/index.css`（`.msg-*` 样式）

**Interfaces:**
- Consumes: Task 3 全部历史 API；Task 4 的 `.toasts` 布局。
- Produces: 全局消息入口（无对外接口）。

- [ ] **Step 1: 实现 MessageCenter**：
  - fixed 右上角 `BellIcon` 按钮（`aria-label`/`title` 用 `msg.title`），未读角标 = `unreadCount()`（订阅 `subscribeToasts`）。
  - 点开：面板（宽 ~380px、max-height ~60vh 内滚动，role="dialog"）列出 `getHistory()`：类型圆点/文案/`at` 用 `toLocaleString()`/count>1 显示 `×n`；错误条目保留"详情"展开（复用 `error.details`，展开 `.toast-detail` 同款 pre）。
  - 每条右侧 `×` 关闭图标 → `deleteMessage(id)`；头部 `msg.clear` 按钮 → `clearMessages()`；打开面板即 `markAllSeen()`；空态 `msg.empty`；点面板外关闭（复用 Search.tsx:62-67 的 window click 模式）；点图标在开/关间切换。
- [ ] **Step 2: App.tsx 挂载 + CSS + i18n 键**（Entry 两语言同填）。
- [ ] **Step 3: 验证** — `npx tsc -b && npm run lint && npm test` 全绿；`npm run dev` 手动核对角标、单删、清空、空态、点外关闭。
- [ ] **Step 4: Commit** — `feat(web): global message center with history panel`

### Task 6: Files（我的文件）接入 dirCache

**Files:**
- Modify: `web/src/pages/Files.tsx`（listCache 用法 → dirCache；import 27 行、CachedList 49 行、文件夹 effect 151-171、scope 切换 effect 212-223、五处 `dropCachePrefix('files:')` 248/265/296/319/413）
- Modify: `web/src/App.tsx`（`onAccount` 处理器，约 201-204 行，`resetCache()` 旁加 `dirCache.dropAll()`）

**Interfaces:**
- Consumes: Task 1 的 `readDir/writeDir/dropPrefix/dropAll`；现有 `cacheKeys.files(scope, folderKey, kind)`（listCache.ts 的键串构造器继续用，仅作字符串）。
- Produces: Files 的缓存行为（冒烟项的依据）；无新导出。

- [ ] **Step 1: 实现读取语义**（改文件夹 effect）：
  - `const cached = readDir<CachedList>(key)`；命中：先回放 `cached.entry.value`（items/token），`!cached.fresh` 时再触发 Step 2 的后台刷新；未命中：现行为（清空 + `fetchPage('', true)`）。
  - key 仍为 `cacheKeys.files(scope, folderKey, kind)`；`writeDir` 替换 fetchPage 成功路径里的 `writeCache`（写 `{items, token}`）。
  - scope 切换 effect 里的 `resetCache()` 改 `dropPrefix('files:')`（Recent/Trash 的 listCache 不再被殃及——其键自带 scope，无泄漏）。
  - 五处变更类 `dropCachePrefix('files:')` 改 `dropPrefix('files:')`；listCache import 移除。
- [ ] **Step 2: 实现后台刷新** `refreshQuiet()`：与 `fetchPage('', true)` 同参数同成功路径（含写缓存、更新 items/token/accountErrors，即合并视图重取第一页整体替换），差异：**不 setLoading、失败不清空 items**（catch → `notifyError(err.message)`，本任务直接接入，后续迁移只删页面内联展示）；用现有 `reqId` 守卫丢弃过期响应；模块级 ref 记录在途 key 防重入。
- [ ] **Step 3: 验证** — `npx tsc -b && npm run lint && npm test && cd .. && go test ./...` 全绿；`npm run dev` 手动核对：进目录秒显（二次进入零请求，Network 面板确认）、改数据后回目录列表已新、刷新按钮强刷。
- [ ] **Step 4: Commit** — `feat(web): files page reads listings through the persistent dir cache`

### Task 7: ShareBrowser 接入 dirCache（含带码分享会话重校验）

**Files:**
- Modify: `web/src/components/ShareBrowser.tsx`（`open` 140-186、`loadFolder` 193-213、fullPlay 318、addVideoFavorites 418 附近）
- Modify: `web/src/shares.ts` + `web/src/shares.test.ts`（新增键构造器）

**Interfaces:**
- Consumes: Task 1 API；Task 2 `reopenKey/shouldSkipReopen`（Task 8 才用守卫，本任务不用）。
- Produces:
  - `shares.ts` 新增 `shareDirKey(source: string, parentId: string): string` → `` `share:${source}:${parentId || 'root'}` ``；`source` = `favoriteId ? String(favoriteId) : (url ?? '')`（调用点算好传入）。
  - 缓存值类型（ShareBrowser 内部）：`type ShareCacheEntry = { items: FileItem[] | null; token: string; shareId?: string; title?: string; owner?: string; protected?: boolean; rootSkipped?: boolean; skipId?: string; skipName?: string }`。
  - `open(code: string, opts?: { force?: boolean })` — force 跳过缓存直取接口并写回（刷新按钮、session 失效重开走 force，且 force 穿透到内部 loadFolder）。

- [ ] **Step 1: 失败测试** `shares.test.ts` 追加：`shareDirKey builds per-share per-folder keys`（`shareDirKey('u1','')` === `'share:u1:root'`、`shareDirKey('u1','f9')` === `'share:u1:f9'`）。
- [ ] **Step 2: 跑测试确认失败**。
- [ ] **Step 3: 实现 `shareDirKey`** + 跑过。
- [ ] **Step 4: 实现 open() 缓存路径**（核心，按 spec「带访问码分享的会话重建」）：
  - 根键 `shareDirKey(source, '')`；`!force` 且 `readDir` 命中：先按条目水合（setShareId/title/owner/items/stack——rootSkipped 条目置 stack=[{id:skipId,name:skipName}] 并走 Step 5 的 loadFolder(skipId)，否则 items=rootItems），`needPass=false`；然后 `entry.protected` 时调 Step 4b 的 `revalidate(code)`。未命中或 force：现流程，成功后 `writeDir` 根条目（含 shareId/title/owner/protected/rootSkipped/skip*）。
  - **4b `revalidate(code)`**：静默调同一 open 接口；成功 → 更新根缓存 savedAt 与 share 元数据，若自发起以来用户未导航（stack 深度未变）才允许用响应根 items 覆盖显示，否则只动缓存不动 UI（Review Focus 4）；`pass_code_required/pass_code_wrong` → 维持现有 needPass 表单流（表单文案仍 `share.need_pass`，错误原因 Task 10 转 notifyError）。
- [ ] **Step 5: 实现 loadFolder 缓存路径**：键 `shareDirKey(source, parentId)`；命中 fresh → 纯回放零请求；命中过期 → 回放 + 后台静默重取（成功写缓存更新显示、失败 `notifyError` 不动旧数据；不 setLoading）；未命中 → 现流程 + `writeDir`。`share_session_missing` → `open(passCode, { force: true })`。
- [ ] **Step 6: 写穿与刷新**：fullPlay/addVideoFavorites 的 items 标记更新后，把同数组 `writeDir` 回当前目录键（当前键 = stack 末或 skipId，root 时为根键）；刷新按钮改 `open(passCode, { force: true })`。
- [ ] **Step 7: 验证** — `npx vitest run src/shares.test.ts` 过；`npx tsc -b && npm run lint && npm test` 全绿；`npm run dev` 手动：分享根/子目录二次进入零请求、带码分享重启后端（`share_session_missing`）自动恢复、带码分享秒显不被重校验打断。
- [ ] **Step 8: Commit** — `feat(web): share browser reads listings through the persistent dir cache`

### Task 8: 搜索标签 Activity 保活（Search + 守卫 + Player 拆分）

**Files:**
- Modify: `web/src/pages/Search.tsx`（渲染分支 298-306）
- Modify: `web/src/components/ShareBrowser.tsx`（open effect 188-191 加守卫）
- Modify: `web/src/components/Player.tsx`（info 加载 effect 47-67 拆分加守卫）

**Interfaces:**
- Consumes: Task 2 `reopenKey/shouldSkipReopen`。
- Produces: 无新导出（行为交付）。

- [ ] **Step 1: Search.tsx**：分支替换为——引擎区包 `<Activity mode={active ? 'hidden' : 'visible'}>`；`tabs.map` 每个标签渲染 `<Activity key={tab.id} mode={tab.id === activeId ? 'visible' : 'hidden'}><ShareBrowser …原 props 原样… /></Activity>`；删除 `key={active.id}`（重挂键）与三元卸载；`closeTab` 不动（卸载即销毁）；`.search-page viewer` 类切换保留。
- [ ] **Step 2: ShareBrowser open 守卫**：`const openedKey = useRef<string | null>(null)`；open effect（188-191）改为：`const key = reopenKey([url, favoriteId]); if (shouldSkipReopen(openedKey.current, key)) return; openedKey.current = key; …原 void open(…)`。表单提交/刷新按钮直接调 open() 不经 effect，不受守卫影响；换账号走整页 remount（pageKey），ref 重置。
- [ ] **Step 3: Player 拆分守卫**（spec：加载与监听分离）：info effect 内先算 `const depsKey = reopenKey([fileId, infoPath, streamURL, account, name])`，`shouldSkipReopen(loadedKey.current, depsKey)` 为真直接 `return`（不 setInfo(null) 不重拉）；否则记 `loadedKey.current = depsKey` 走原加载体。keydown 监听 effect（80-89）与 canPlayType effect（74-78）不动（重跑幂等/必须重挂）。视频回到标签从原进度继续（Review Focus：隐藏期间音频继续 = 明确取舍）。
- [ ] **Step 4: 验证** — `npx tsc -b && npm run lint && npm test` 全绿；`npm run dev` 手动：开两个分享标签互切——无网络请求、目录位置/选择/滚动原样；播放中切走再回来视频不重载；关闭标签内容销毁（重新打开重新请求）。
- [ ] **Step 5: Commit** — `feat(web): keep search share tabs alive with Activity and reopen guards`

### Task 9: 通知迁移（一）：文件类页面

**Files:**
- Modify: `web/src/pages/Files.tsx`、`Recent.tsx`、`Tasks.tsx`、`Transfers.tsx`、`Trash.tsx`、`VideoFavorites.tsx`

**Interfaces:**
- Consumes: Task 3 `notify/notifyError`。
- Produces: 这六页不再持有 error/notice state、不再传 `notice`/`error` 给 StatusBar。

机械迁移，每页同一模式（TDD 不适用——组件级无 DOM 测试，验证靠 tsc/lint/冒烟）：

- [ ] **Step 1: 每页**：删 `error`/`notice` useState；`setError(msg)` → `notifyError(msg)`（ApiError 场景沿用 `(err as Error).message`）；`setNotice(msg)` → `notify(msg, 'ok')`；删除页面内 `<p className="error">{error}</p>`；StatusBar 调用去掉 `notice`/`error` 实参。
  - 特例：**Files 的 accountErrors 内联 `<p>` 保留**（持续型列表注记，builder check 已定）；`fetchPage` 失败保持现"清空 items"语义不变，只把 setError 换 notifyError；Task 6 的 `refreshQuiet` 已用 notifyError，无需再动。
  - 轮询类页面（Tasks/Transfers）的失败提示依赖 api.ts 去重 + Task 3 历史去重，无需节流。
- [ ] **Step 2: 验证** — `npx tsc -b && npm run lint && npm test` 全绿（tsc 会揪出漏改的 props 传递）。
- [ ] **Step 3: Commit** — `refactor(web): file pages report through notifications instead of inline errors`

### Task 10: 通知迁移（二）：分享族与其余 + StatusBar 瘦身

**Files:**
- Modify: `web/src/components/ShareBrowser.tsx`、`web/src/pages/Favorites.tsx`、`Search.tsx`、`Settings.tsx`、`Debug.tsx`、`web/src/components/AccountSection.tsx`、`Player.tsx`
- Modify: `web/src/components/StatusBar.tsx`（删 `notice`/`error` props）
- Modify: `web/src/index.css`（删 `.status-note` 相关规则；`.notice.danger` 保留——App 横幅在用）

**Interfaces:**
- Consumes: Task 3 API；Task 7 的 ShareBrowser 现状。
- Produces: StatusBar 只剩 `selected`/`total`；全应用事件提示只走浮窗。

- [ ] **Step 1: 分享族迁移**（同 Task 9 模式 + 特例）：
  - ShareBrowser：非表单的 `openError`/`setError` → `notifyError`；**needPass 表单保留**，表单文案固定 `t('share.need_pass')`（不再内嵌错误原因，码错误原因由浮窗说，spec 判断已批）；`pass_code_required` 静默切表单不弹浮窗（apiGetQuiet 现状）。
  - Player：信息获取失败 `setError` → `notifyError`，删内联；`unsupported` 提示**保留内联**（持续状态，非事件）。
  - Debug：各 `setError` → `notifyError`；`result.semantic_error` 等**探测结果内容**保留内联（结果注记，非事件提示）。
  - Search/Settings/Favorites/AccountSection：同模式；Search 的 `run()` 用 apiGet 已自动浮窗，本地 error state 直接删。
- [ ] **Step 2: StatusBar 瘦身**：组件删 `notice`/`error` props（签名只剩 `selected/total`）；此时全仓库无调用点再传它们——`npx tsc -b` 是完整性证明；删 `.status-note` CSS。
- [ ] **Step 3: 验证** — `npx tsc -b && npm run lint && npm test && cd .. && go test ./...` 全绿；`npm run dev` 手动：任意页面触发错误只出浮窗不出现内联红字、成功操作出中性浮窗、状态栏只剩计数。
- [ ] **Step 4: Commit** — `refactor(web): unify all event notices into the notification center`

### Task 11: 版本 2.1.2 + 冒烟清单 + 全量验证 + 构建

**Files:**
- Modify: `Makefile`（`VERSION ?= 2.1.1` → `2.1.2`）、`manifest`（`version=2.1.1` → `2.1.2`）
- Modify: `docs/smoke-checklist-multi-account.md`（追加冒烟项）

**Interfaces:** 无。

- [ ] **Step 1: 冒烟项追加**（编号顺延，编号按现有清单实际尾号）：
  - 缓存：我的文件/分享/搜索标签进入浏览过的目录秒显且零请求（DevTools Network 确认）；>24h（可临时把 `DIR_CACHE_FRESH_MS` 调小验证）进目录先显缓存、后台刷新成功静默更新；断网刷新失败浮窗报错且旧列表保留；刷新按钮强制请求并更新缓存；**在途刷新/重校验完成时正在浏览的用户不被回拽、列表不被清空**（Review Focus 4）。
  - 标签保活：两个搜索分享标签互切零请求、位置保留；播放中切换不重载；关闭标签销毁。
  - 通知中心：错误红/成功中性右上角滑入滑出 5s 关；图标角标、面板单删、清空、空态；同错误重复只记一条 ×n 并重新点亮未读。
  - 带码分享：重启后端后进带码分享秒显且自动重建会话；跨重启（清 sessionStorage 态）无码时弹访问码表单。
- [ ] **Step 2: 全量验证** — `cd web && npm test && npm run lint && npx tsc -b && cd .. && go test ./...` 全绿。
- [ ] **Step 3: 版本号 + 构建** — 改 Makefile/manifest；`make fpk` 产出 `dist/pikpak-2.1.2-x86.fpk`；按既定惯例 `cp dist/pikpak-2.1.2-x86.fpk /Users/fengyao/remote/fn-private/`（覆盖同版本旧包）。
- [ ] **Step 4: Commit** — `chore: release 2.1.2`（正文一句话概括三件套）。
