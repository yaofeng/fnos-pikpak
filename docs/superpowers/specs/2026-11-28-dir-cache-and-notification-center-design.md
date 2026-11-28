# 目录缓存 + 搜索标签保活 + 通知中心 设计（2.1.2）

日期：2026-11-28　|　状态：已批准　|　目标版本：2.1.2

## 意图

三件事，一个版本：

1. **目录缓存**：我的文件、分享收藏夹、全网搜索打开的分享页，浏览过的目录内容持久缓存（localStorage，重启保留）。再次进入秒显；缓存超过 24 小时后台异步刷新，成功静默更新，失败浮窗报错。刷新按钮 = 强制请求并更新缓存时间戳。
2. **搜索标签保活**：全网搜索打开的分享标签，切换时不再重新挂载/等待，关标签才销毁。目的是性能（不等待），机制选全局架构一致的原语。
3. **通知中心**：所有事件提示（错误与成功，包括原状态栏提示）统一为右上角 macOS 风格浮窗，5 秒自动关闭；新增全局"消息"图标，点开历史消息面板，支持单条删除与清空。

版本号：Makefile `VERSION` 与 `manifest` 同步 2.1.2。交付后按惯例把构建产物复制到 remote/fn-private。

## 现状（改造面清单）

- `web/src/listCache.ts`：内存 Map，无时间戳、永不过期，仅在刷新/数据变更时失效，重启即空。消费方：Files（`files:` 键）、Recent（`recent:`）、Trash（`trash:`）、App（换账号时 `resetCache()`）。
- `web/src/components/ShareBrowser.tsx`：完全无缓存，每次进目录都请求；被 Favorites（收藏夹模式）、Search（搜索标签模式）复用。
- `web/src/pages/Search.tsx:298`：`{active ? <ShareBrowser key={active.id}/> : 搜索引擎区}`——只挂载活动标签，切换即卸载重挂，靠 `initialPassCode` 缓解但目录仍重新请求。
- `web/src/api.ts:55`：API 错误已自动 `notifyError`（浮窗）。
- `web/src/components/Toaster.tsx`：浮窗当前**右下角**、无出入场动效、8 秒自动关闭；`toast.ts` 仅错误、自动消失后无痕迹。
- 各页面同时保留本地 error/notice state + 内联 `<p className="error">`，与浮窗**双重显示**；StatusBar 的 `notice`/`error` 属性承载成功/失败文案（Favorites 甚至两个都传）。

## 方案与取舍

### 目录缓存

- **A（选定）：localStorage + LRU**。新模块 `dirCache.ts`，条目带存入时间，上限 300 目录，超出淘汰最久未访问的。24h 阈值跨重启才有意义，持久化是需求本身（用户已确认）。
- B 仅内存：实现最简但重启即空、24h 触发不到，弃。
- C IndexedDB：≤300 条小 JSON 用不上异步存储，复杂度不值，弃。

### 搜索标签保活

- **A（选定）：`<Activity>` + 已打开守卫**。与页面保活（App.tsx:423）同一原语，架构一致；隐藏自动拆 effects（后台标签副作用停止）。Activity 重见时会重跑 effects，给 ShareBrowser 的打开 effect 加"已打开过则跳过"守卫（守卫判定抽纯函数进 vitest）。
- B CSS `hidden`：行为等价但引入第二套保活原语，且隐藏标签的 effects 继续跑，弃。
- C 页面状态仓库：keepalive 设计里已否过（逐页搬运 state，漏一处丢一处），弃。

### 通知中心

- **A（选定）：扩展 `toast.ts` 存储 + 新 `MessageCenter` 组件**。每次 notify 同时进"活动浮窗"（5 秒自动关）与"历史列表"（会话内保留，面板管理）。
- B 只改样式不加历史：丢掉"5 秒后想回看"的场景，弃。

## 详细行为

### ① dirCache（新模块 `web/src/dirCache.ts`）

- 条目：`{ items, token?, savedAt, extra? }`；键规则：
  - 我的文件：沿用 `cacheKeys.files(scope, folderKey, kind)` 的键形（自带账号/合并视图隔离）；
  - 分享：`share:${favoriteId 或 url}:${parentId || 'root'}`；**根条目的 extra 存 `{shareId, title, owner, protected}`**——命中新鲜根缓存时跳过打开接口直接进（pass 码保护分享同理，见守卫语义）。
- 读语义（进目录时）：无缓存 → 正常请求并写入；`savedAt < 24h` → **纯缓存命中，零请求**；`≥ 24h` → 先显缓存，同时后台刷新：成功则替换 items 与 savedAt 并更新显示，失败 `notifyError`（不展示加载态打断，旧数据不动）。
- **带访问码分享的会话重建**（builder check 结论）：服务端分享会话约 2 小时且随进程重启消失（shareSessionTTL），比 24h 缓存短得多——纯跳过 open() 会让"秒显"之后第一次会话依赖调用才爆 `share_session_missing`。故：**无保护分享**新鲜根缓存直接跳过 open()（首次进子目录若会话缺失，现有 reopen 路径静默恢复，收藏夹模式服务端读密封码、无感）；**带保护分享**先秒显缓存内容，同时后台静默跑一次 open() 重建会话并刷新根缓存 savedAt——此次校验不得重置用户已产生的导航状态（目录栈/选择），只在无码可用（跨重启的链接模式）失败时按现状弹访问码表单；加入收藏/收藏视频因此不会存进空码。
- 刷新按钮 = 无视缓存强制请求，成功后写回新 savedAt。
- LRU：命中即触碰；写入超 300 条淘汰最久未触碰者。localStorage 配额异常：逐条淘汰最旧直到写入成功，仍失败则放弃缓存（功能不受影响，只是不缓存）。
- 存储可注入（模块函数带可选 storage 参数，默认 `window.localStorage`），node 环境可测；键统一前缀 `pikpak-dircache:v1:`，解析失败的条目静默丢弃。
- 写穿：fullPlay / addVideoFavorites 对 items 的标记（restored/favorited）同步写回当前目录缓存条目。
- 接入：
  - Files：listCache 用法替换为 dirCache；后台刷新用 `fetchPage` 的变体（失败**不清空**现有 items——现在 `fetchPage('', true)` 失败会 setItems([])，后台路径必须保旧数据）；合并视图后台刷新重取第一页并整体替换，与手动刷新行为一致。
  - ShareBrowser：open() 与 loadFolder() 均走读语义；needPass 表单流仅在无新鲜根缓存时出现。
  - Recent/Trash 维持 listCache 不动（会话内缓存已够用，不在需求三源之内）。
  - App 换 PikPak 账号处（App.tsx:202 旁）同步 `dirCache.dropAll()`——`all` 合并视图缓存背后的账号集合已变，与 `resetCache()` 同理。

### ② 搜索标签保活（Search.tsx）

- 每个标签：`<Activity key={tab.id} mode={tab.id===activeId?'visible':'hidden'}><ShareBrowser …/></Activity>`；搜索引擎结果区也包一个 Activity（`mode={activeId===null?'visible':'hidden'}`），切到标签后结果列表 DOM 与滚动保留。
- ShareBrowser 打开 effect 加守卫：`shouldSkipReopen(opened)`（纯函数，opened 为 ref）——重见时 effects 重跑但不再调用 open()，目录栈、选择、滚动原样保留。
- **Player 同款处理**（builder check 结论）：Activity 重见会重跑 Player 的加载 effect——回标签视频从零重播、重新拉流，违背"切换不等待"。把 Player 的"取信息+设流"effect 与"事件监听/清理"effect 拆开，前者加已加载守卫（守卫判定与 ShareBrowser 共用同一纯函数），后者照常重挂。回到标签视频从原进度继续；隐藏期间音频继续播放，与现状页面级切换一致，不做隐藏自动暂停（此为明确取舍，非遗漏）。
- closeTab 移除标签 → Activity 随之卸载，内容销毁（现状语义不变）。
- `onState`/`tabStates` 管道保留（右键"加入收藏"仍读它）；`key={active.id}` 的重挂载键删除。

### ③ 通知中心

- `toast.ts` 扩展：消息 `{id, message, detail?, kind: 'error'|'ok', at}`；两条队列——活动浮窗（现 dedupe/上限 5 语义不变）+ 历史列表（上限 200，会话内存，重启清空；每条 `seen` 标记）。新 API：`notify(message, kind, detail?)`（notifyError 成为 error 别名）、`deleteMessage(id)`、`clearMessages()`、`markAllSeen()`、未读数。
- **历史去重**（builder check 结论）：轮询页每 2–8 秒重发同一失败，历史按"同文案刷新原条目"合并——更新时间戳、累计次数（面板显示 ×n），已读条目因再次发生重新标记未读（角标随之点亮）；不同 detail 就地更新。
- `Toaster.tsx`：容器右下角 → **右上角**；出入场动效仿 macOS 通知（右侧滑入+淡入 cubic-bezier ease-out，关闭反向滑出）；8s → **5s**；成功消息中性色样式，错误维持红。浮窗本体保留"详情/关闭"。
- 新 `MessageCenter.tsx`（App 全局挂载，Toaster 旁）：fixed 右上角消息图标（未读角标），点开下拉面板：历史列表（时间、类型、文案，错误可展开详情）、每条右侧关闭图标单删、顶部"清空列表"按钮、点开即 `markAllSeen()`、点外部关闭。空态文案。
- 迁移（删除本地 error/notice state 与内联 `<p className="error">`，改调 notify）：
  Files、Recent、Tasks、Transfers、Trash、VideoFavorites、Search、Settings、Favorites、Debug、ShareBrowser、Player、AccountSection。
- `StatusBar` 瘦身为仅计数（`selected`/`total`），`notice`/`error` 属性与调用点删除；`.status-note` 样式清理。
- **不迁移**：App 顶部"未绑定/需重新授权"横幅是持续状态（带操作按钮），保留原位。
- i18n：新增键（消息、清空列表、暂无消息、时间格式沿用现有 dates 工具），中英同步补。

## 非目标

- 后端零改动（纯 `web/src` + 版本号）。
- 消息历史不跨重启持久化（用户未要求；持久化是日志系统需求，另议）。
- Recent/Trash 的缓存升级、per-fnOS-user 的缓存命名空间隔离（同浏览器换 fnOS 用户共用缓存，仅目录名元数据、24h 过期、300 条上限，已确认可接受）。
- 浮窗富交互（动作按钮、分组）不做。

## 测试与验证

- vitest（node 环境，仓库无 DOM 测试栈、不新增依赖）：`dirCache.ts`（TTL 判定、LRU 淘汰、配额降级、键隔离）、Activity 重见守卫纯函数、`toast.ts` 扩展（双队列、上限、未读数）。
- 现有测试跟随迁移更新（api.test、listCache.test 保留服务 Recent/Trash 的部分）。
- `npm test`、`npm run lint`、`npx tsc -b`、`go test ./...` 全绿。
- `docs/smoke-checklist-multi-account.md` 增补冒烟项：缓存秒显/24h 后台刷新/失败浮窗、标签切换不等待、消息中心单删/清空/角标。

## 留给 builder 的

- dirCache 具体函数签名与 localStorage 读写分片方式（每条一键 vs 单大键）。
- macOS 动效的具体 keyframes/时长（入场 ~300ms、出场 ~200ms 起步，可调）。
- 消息面板的定位/尺寸细节与移动端表现（本项目无移动端专项，桌面优先）。
- 迁移中各页 setNotice 语义到 kind:'ok' 的映射核对（如"已提交（后台进行中）"类提示统一 ok）。
- Player 内联错误的迁移注意播放中断场景的提示时机。
