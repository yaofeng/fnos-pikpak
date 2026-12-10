# 分享收藏夹：树形索引缓存、全量搜索、类型预览 设计

日期：2026-12-08　|　状态：已实现　|　目标版本：2.4.7　|　范围：web 前端 + Go 服务端（SQLite）

## 意图

分享收藏夹是绕过 PikPak 无「按文件名搜索」能力、并让重复浏览不再等待的主要入口。这次把五件事一起落地：

1. 列表去掉目录前的展开箭头；已收藏/已转存徽标固定在最前，不再挤占文件类型图标的位置。
2. 为分享收藏夹建立服务端 SQLite 树形缓存：分享 → 根目录 → 子目录……。每级记录抓取时间、条目数、是否抓全、完整文件列表（名称、大小、类型、修改时间等）。
3. 搜索改为查这份索引：收藏夹首页搜所有收藏分享里的文件；进入某目录后搜该目录及全部子孙目录。
4. 设置页提供缓存 JSON 导出/导入，并显示索引状态。
5. 预览/完整播放按类型区分：视频保持现状；图片用浮窗预览，左右箭头切换同目录图片，禁用完整播放，双击=预览；其他类型两者都禁用。

为什么现在做：PikPak 不提供文件名搜索 API，现有搜索只是对本层已加载行做前端过滤；分享多、目录深时，重复进入目录每次都在等网络。服务端进入分享时本来就会递归走完整个分享统计文件数/总大小，这份遍历可以直接落库，不必再爬第二次。

## 目标

- 分享收藏夹打开后，后台串行、限速地把所有收藏分享的完整目录树索引进 SQLite；24 小时内不重复爬。
- 浏览分享目录优先读缓存；新鲜则零上游请求，过期则先显示旧数据并后台刷新。
- 首页与分享内搜索都查索引，支持全部分享 / 单分享子树两种范围。
- 缓存可整体导出为 JSON、从 JSON 合并导入；导入采用「较新记录为准」。
- 预览/完整播放的可用性、双击行为、图片浮窗交互按文件类型正确区分。

## 非目标

- 不搜索「我的文件」或回收站；只索引分享收藏夹里的分享。
- 不做分页/虚拟滚动。单个目录缓存命中时最多返回 2000 行，超出在界面提示；搜索最多返回 500 条，超出提示总数。
- 不做离线浏览：缓存仍在服务端，断网时页面本身打不开。
- 不加密缓存导出文件（备份导出已有加密能力，本次复用导出/导入的交互样式但不复用加密）。
- 不把分享缓存并入「完整备份」文档；备份与缓存导出保持两个入口。
- 不改图片缩略图代理、下载队列、转存语义。

## 反目标

- 「首页搜索」只搜已浏览过的目录，不是全部分享 → 不满足需求。
- 搜索与浏览各用一份缓存、结果互相对不上 → 不满足需求。
- 每个目录打开时仍要请求 PikPak 才能显示徽标 → 缓存没有真正提速。

## 约束

- 缓存必须按 fnOS uid 隔离；不同用户不共享任何分享行、路径或徽标。
- 分享会话与访问码 token 不能进缓存、不能进导出文件；缓存的只有目录与文件元数据。
- 生产 SQLite 是 `modernc.org/sqlite`，单连接（`SetMaxOpenConns(1)`），迁移只能追加，不能改已应用的迁移。
- PikPak 列表接口每页 100 条；分享浏览接口 `/api/share/files` 当前只取第一页，前端没有「加载更多」。
- 上游有全局限速（10 req/s，突发 20）；后台索引必须串行，避免和用户操作抢流量。
- 现有本地缓存 `web/src/dirCache.ts` 同时服务「我的文件」与分享；分享部分退役，我的文件不动。

## 现状

- 分享浏览缓存：`web/src/components/ShareBrowser.tsx` 用 localStorage 的 `dirCache`（最多 300 条，24 小时新鲜），根条目兼作分享元信息。服务端没有分享目录缓存。
- 服务端统计：`internal/httpapi/share_stats.go` 的 `shareTotals` 在进入收藏分享时后台 BFS 整个分享，只把总数写进 `share_favorites`；没有保存目录与文件。
- 搜索：`files.ts` 的 `filterFiles` 只过滤当前层已加载的 `items`；分享收藏夹首页搜索只过滤收藏名称/创建者/share id。
- 列表：`FileTable.tsx` 左侧固定 24px 列放目录展开箭头；徽标在名称单元格内、文件类型图标之前。
- 预览/播放：`ShareBrowser` 的预览/完整播放只判断 `isVideo`；`Player.tsx` 只有 `<video>` 播放器。
- 设置页：已有备份导出/下载、导入文件选择、通知反馈的成熟模式可复用。

## 方案与取舍

### 选中：统一服务端树缓存

现有 `shareTotals` 的遍历改成「边遍历边落库」；`/api/share`、`/api/share/files` 改为缓存优先；新增 `/api/share-cache/search` 查 SQLite；收藏夹列表加载时触发单 worker 串行补齐；分享侧 localStorage 缓存退役。

- 优点：索引与浏览一份真相；跨设备/重启仍在；徽标写进缓存后读取零上游请求；复用已有遍历。
- 代价：后端与 DB 工作量最大；DB 随收藏规模增长（用清空/导出兜底）。

### 淘汰：浏览仍走 localStorage，另建搜索索引

索引和浏览两份缓存会不一致，徽标/过期逻辑要维护两套，localStorage 300 条上限仍在，且不符合「缓存用 SQLite 管理」。弃。

### 淘汰：前端 SQLite（WASM/OPFS）

包体大、缓存只在本浏览器、换设备即丢，服务端该爬的仍要爬；对 NAS 服务端应用不划算。弃。

### 搜索实现取舍

- **选中：`name_lower LIKE '%词%'`（逃生 `%`/`_`/`\`）。** 中文短词（1–2 字）可用，无需分词；按用户/分享过滤后的行数在可接受范围。SQLite 的 `lower()` 不处理非 ASCII，所以归一化在 Go 里做，查询词也先在 Go 里 `strings.ToLower`。
- 淘汰 FTS5：`trigram` 分词对 1–2 字中文查询不友好，且增加索引体积与迁移复杂度。

## 详细行为

### 1. 列表 UI

**表头/行结构（`FileTable.tsx`）**
- 删除目录前的展开箭头按钮与 `ChevronRight` 的使用；单双击选择/打开行为不变（双击目录进入）。
- 原来的 24px 左列改名为状态列 `col-status`：行有徽标（已收藏/已转存）时画在这里，没有则空。文件类型图标回到名称单元格开头，因此所有行的图标横向位置一致，徽标不再把图标往右推。
- 名称单元格顺序：类型图标 → 名称 →（可选）账号小字。徽标不再放在名称单元格内。
- `Favorites.tsx`、`VideoFavorites.tsx` 里的空 `col-open` 列一并删除，列表名称从最左开始。
- 图标视图不动（徽标仍叠在预览左下角）。

### 2. SQLite 树形缓存

**迁移（追加一条）**

```sql
CREATE TABLE share_cache_dirs (
  uid          INTEGER NOT NULL,
  share_id     TEXT NOT NULL,
  folder_id    TEXT NOT NULL DEFAULT '',   -- '' 为分享根
  fetched_at   TEXT NOT NULL,              -- RFC3339Nano
  complete     INTEGER NOT NULL DEFAULT 0, -- 是否抓完该目录所有页
  item_count   INTEGER NOT NULL DEFAULT 0, -- 该目录直属条目数
  PRIMARY KEY (uid, share_id, folder_id)
);

CREATE TABLE share_cache_entries (
  uid           INTEGER NOT NULL,
  share_id      TEXT NOT NULL,
  file_id       TEXT NOT NULL,
  parent_id     TEXT NOT NULL,             -- '' 表示分享根
  name          TEXT NOT NULL,
  name_lower    TEXT NOT NULL,             -- Go strings.ToLower 后的名字
  kind          TEXT NOT NULL,             -- drive#folder / drive#file
  size          INTEGER NOT NULL DEFAULT 0,
  category      TEXT NOT NULL DEFAULT '',
  mime_type     TEXT NOT NULL DEFAULT '',
  modified_time TEXT NOT NULL DEFAULT '',
  phase         TEXT NOT NULL DEFAULT '',
  restored      INTEGER NOT NULL DEFAULT 0, -- 上次标注的「已转存」
  favorited     INTEGER NOT NULL DEFAULT 0, -- 上次标注的「已收藏」
  PRIMARY KEY (uid, share_id, file_id)
);
CREATE INDEX idx_share_cache_entries_parent
  ON share_cache_entries(uid, share_id, parent_id);
CREATE INDEX idx_share_cache_entries_name
  ON share_cache_entries(uid, name_lower);

CREATE TABLE share_cache_state (
  uid          INTEGER NOT NULL,
  share_id     TEXT NOT NULL,
  title        TEXT NOT NULL DEFAULT '',
  owner        TEXT NOT NULL DEFAULT '',
  indexed_at   TEXT NOT NULL DEFAULT '',   -- 最近一次完整走完
  attempted_at TEXT NOT NULL DEFAULT '',   -- 最近一次尝试结束（成功/失败/截断）
  dirs         INTEGER NOT NULL DEFAULT 0,
  entries      INTEGER NOT NULL DEFAULT 0,
  truncated    INTEGER NOT NULL DEFAULT 0, -- 撞到页数上限
  error        TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (uid, share_id)
);
```

- 目录行本身也是一条 `share_cache_entries`（`kind='drive#folder'`），挂在它的父目录下；路径与子树查询都靠 `parent_id`。
- 一个目录的写入是事务：`DELETE FROM share_cache_entries WHERE uid=? AND share_id=? AND parent_id=?` → 批量 UPSERT 插入 → UPSERT `share_cache_dirs`。遍历中途失败不会留下半页数据。UPSERT 用 `ON CONFLICT(uid, share_id, file_id) DO UPDATE`，文件被移到新目录时旧位置的行会被改挂，而不是撞主键失败。
- 目录替换带时间戳守卫：事务里先读该目录现有的 `fetched_at`，只有写入方的时间不早于它时才替换；导入与爬取同时发生时，较新的那份不会被旧数据盖掉。
- 徽标在写入时标注并入库：爬取时为整个分享一次性取视频收藏集合与 `packCopies`，避免每个目录都做一次上游列举；浏览时按当前请求标注。读缓存不再调用 `packCopies`。
- 转存/下载/完整播放成功后（`videos/prepare` 新建或复用副本）、`share/restore` 成功后，服务端把对应条目置为 `restored=1`；收藏视频成功置 `favorited=1`，取消视频收藏置 `favorited=0`。条目不在缓存里时这些更新是空操作。
- 删除分享收藏时同时删除该 `uid + share_id` 的全部缓存（三张表），并取消该分享在跑的爬取；重新收藏后重新爬。
- 清空缓存（`DELETE /api/share-cache`）同时把该用户 `share_favorites` 的统计重置为未计数（`file_count=-1, total_size=0, stats_at=''`），列表回到「待计数」状态，而不是留着过期总数。

**新鲜度与读取**
- 目录新鲜 = `share_cache_dirs.fetched_at` 在 24 小时内且 `complete=1`。
- `/api/share/files`：
  - 默认缓存优先。新鲜 → 直接返回库里的行（带已存徽标），零上游请求。
  - 过期但有缓存 → 先返回旧行，同时把该分享排进后台索引队列刷新。
  - 无缓存 → 上游逐页抓该目录（最多 20 页/2000 条），事务落库并返回；还有下一页时继续在后台爬。返回 `total`、`truncated`。
  - `refresh=1`：忽略缓存，上游抓该目录全部页（同样受 20 页上限）并替换，返回。
- `/api/share`（打开分享）：
  - 收藏分享且无访问码、根目录缓存新鲜 → 用 `share_favorites` + 缓存根条目组装响应，不重新抓目录。
  - 但缓存命中前先查服务端 `ShareSessions`：会话缺失（进程重启、超过 2 小时）时，用收藏里的访问码（无码分享为空码）同步调用一次 `GetShare`，播种会话后再返回缓存条目。这样预览、转存、子目录请求不会陷入「会话缺失 → 强制重开 → 仍只读缓存」的循环；分享已失效/需要密码等打开错误照常返回。
  - 有访问码 → 照旧调用 `GetShare` 重建会话，顺手刷新根目录缓存。
  - `refresh=1` → 忽略根缓存，调用 `GetShare` 并刷新根目录；工具栏「刷新」与 `open(force)` 走这个参数。
  - 无缓存 / 链接打开（非收藏）→ 照旧调用 `GetShare`，响应同时落库根目录；链接打开不触发全量爬。
  - 响应字段不变（`share_id/title/owner/protected/items/next_page_token`），客户端不需要认新的打开协议。

### 3. 后台索引器

- 一个进程级 worker，全局串行（一次只爬一个分享），按 `(uid, share_id)` 去重；进度存内存。
- 触发/到期规则（`share_cache_state.attempted_at` 记录最近一次尝试结束）：
  - 从未尝试 → 到期。
  - 上次成功且 `indexed_at` 超过 24h → 到期。
  - 上次失败 → 按 `error_kind` 决定退避窗口（见下），`attempted_at + 窗口` 之后才到期；退避避免列表轮询把坏分享无限重排。
  - 上次撞页数/时间上限（`truncated=1`）→ 按成功对待，24h 后再试，避免巨分享被立刻反复爬。
  - 正在爬 → 不重复入队。
- 触发点：
  - `GET /api/share-favorites`：把该用户所有到期的收藏排进队列，随即返回（不阻塞列表）。
  - 新增收藏、进入收藏分享：把该分享排进队列（仍受到期规则约束，进入只是提前触发）。
  - `POST /api/share-cache/rebuild`：忽略到期规则，立即重新排队（全部分享，或指定 `share_id`）。`mode` 决定两件事里的后者——`full`（默认）带 force 重抓每个目录；`resume` 保留完整且未过期的目录，只抓上次没抓到的，用于接着中断/失败的爬取继续。
  - 导入缓存后不自动重建。
- 单次爬取流程：
  1. 取默认账号客户端；用会话里的 pass token，没有就带收藏里解封的访问码 `GetShare`。
  2. BFS：对每个目录，若已有新鲜且完整的缓存且不是 force，只把它已知的子目录入队，不请求上游；否则抓全部页、标注徽标、事务替换。force 爬取会重新抓每个目录，但不清表，靠目录事务替换。
  3. 累计文件数与总大小，结束时写 `share_favorites.file_count/total_size/stats_at`（沿用现有字段与展示）。
  4. 一次完整走完（未截断、未失败）后做修剪：以本次访问到的目录集合为准，删除未访问的 `share_cache_dirs` 行、`parent_id` 不在访问集合里的条目、以及不在访问集合里的目录条目。这样上游删掉/移走的子目录不会永久留在索引里。截断或失败的爬取不修剪。
  5. 全部成功才写 `indexed_at`；无论成败都写 `attempted_at`；撞到页数上限写 `truncated=1`；失败写 `error`、`error_kind` 并保留已写入目录，按下面的窗口退避再试。
  6. 状态接口把状态收敛成 `crawling | partial | failed | indexed | never` 与 `updated_at`：撞限的爬取是 `partial`，且被中断的目录行确实已落库，所以 `updated_at` 取中断时刻（`attempted_at`）而不是空的 `indexed_at`；失败但有已写入行的分享同样以中断时刻为准，失败且一行没写才回到「尚未索引」。
- 失败分类与重试窗口（`shareCacheFailurePolicy`）：`unavailable`（分享失效/取消/访问码错）24h、`auth`（授权失效，需用户重新登录）6h、`rate_limited` 10 分钟（服务端 `Retry-After` 更长则听它的）、`server`（5xx）30 分钟、`network` 15 分钟、其余 1h。只存 `error_kind`，重试时刻由它推导，避免两份时间戳漂移。
- 反馈：设置页与缓存管理页轮询状态时比对快照，**新结束的一次尝试**才上报一次——失败进消息中心（错误级，附带下次重试时间），中断进消息中心（警告级，附「只补齐缺失」的续抓提示）。首次快照只作为基线，不回放历史失败。
- 上限：单分享总页数 2000、单次最长 15 分钟；撞限即停并标记不完整。原来「分享太大就不计数」的 400 页语义由这套上限取代。
- 取消：worker 每次写目录、写统计前检查该分享是否仍在收藏里、以及该用户的缓存代数是否变化；`DELETE /api/share-cache` 与删除收藏会推进代数/取消任务，正在跑的爬取不会把刚清掉的缓存又写回来。目录写入本身还有时间戳守卫，导入的较新数据不会被旧爬取覆盖。
- 进度：`shareCacheCrawler` 维护 `crawling`、`folders_done`、`entries_done`；状态接口读取。

### 4. 搜索

**接口** `GET /api/share-cache/search?q=…[&share_id=…&folder_id=…][&limit=…]`

- 不带 `share_id`：搜该用户所有收藏分享（`JOIN share_favorites`），首页用。
- 带 `share_id` + `folder_id`：搜该分享内该目录及全部子孙目录；`folder_id=''` 为分享根。
- 查询语法：`|` 表示 OR，`&` 表示 AND。先按 `|` 分组，组内再按 `&` 拆分；组内每个词都要命中（AND），任一组命中即返回（OR）。`a&b|c` 等价于 `(a AND b) OR c`。词项去首尾空格、转小写并做 LIKE 转义；空词项忽略，全部为空（包括只输入 `&`/`|`）时返回空结果。符号按字面解析，不支持转义。
- 子树用递归 CTE，名称条件按上面的分组动态拼成 `(term AND …) OR (term AND …)`：

```sql
WITH RECURSIVE sub(id) AS (
  SELECT ?
  UNION
  SELECT e.file_id FROM share_cache_entries e JOIN sub s ON e.parent_id = s.id
  WHERE e.uid = ? AND e.share_id = ? AND e.kind = 'drive#folder'
)
SELECT e.* FROM share_cache_entries e JOIN sub s ON e.parent_id = s.id
WHERE e.uid = ? AND e.share_id = ?
  AND ((e.name_lower LIKE ? ESCAPE '\' AND e.name_lower LIKE ? ESCAPE '\') OR e.name_lower LIKE ? ESCAPE '\')
ORDER BY e.name_lower, e.file_id
LIMIT ?;
```

- 结果含：`share_id`、分享显示名、`file_id`、`parent_id`、名称、类型、大小、mime/分类、修改时间、存储的两枚徽标、`path`（从分享根到父目录的 `{id,name}` 数组）。
- 路径由批量祖先查询构建（收集 parent_id，按层批量取目录行），不做逐条 N+1。
- 默认 `limit=200`，上限 500；额外返回 `total` 与 `truncated`（`limit+1` 探测）。
- 结果里目录和文件都返回：目录可作为搜索结果直接进入。

**收藏夹首页（`Favorites.tsx`）**
- `q` 非空时不再过滤收藏行，改为 300ms 防抖调用全量搜索，显示扁平结果表：文件名、所属分享、路径、大小、修改时间。空 `q` 恢复收藏列表。
- 双击结果：文件 → 打开对应分享并定位到所在目录；目录 → 打开分享并进入该目录。实现上给 `ShareBrowser` 增加 `initialPath?: {id,name}[]`，`open()` 在解析完根/跳级根之后按该路径恢复目录栈并加载最深目录。
- 结果行可多选，工具栏在搜索状态下提供：预览（单选的图片/视频；视频走分享自身的签名流）、完整播放（单选的视频，转存到 Pack From Shared 后播放）、转存（选中行，跨分享时按 `share_id` 分组调用）、收藏视频（选中的视频）、打开所在位置（单选的文件夹或附件所在目录）。分享会话缺失（进程重启、过期）时先按收藏里封存的访问码重新打开分享，再重试一次。
- 结果表的文件名列最宽约 60 字、位置列最宽约 30 字，超出省略，悬浮显示全文。
- 顶部提示若仍有分享在索引中：「索引更新中，结果可能不完整」。

**分享内（`ShareBrowser.tsx`）**
- `q` 非空时改为服务端子树搜索，结果替代当前目录表格；额外显示「位置」列（相对当前目录的路径）。清空 `q` 恢复目录列表。
- 双击目录结果 → 把目录栈直接设为该结果的 `path` 并加载；双击文件结果 → 按类型预览/完整播放。
- 结果行仍可选中，预览/完整播放/转存/下载/收藏视频工具栏继续对选中行生效。
- 结果为空：区分「本层无匹配」与「子树无匹配」的文案；索引进度未完成时附提示。

### 5. 缓存导出/导入与设置页

**导出** `GET /api/share-cache/export`
- 按当前 uid 流式输出 JSON（`Content-Disposition: attachment; filename="share-cache-YYYYMMDD.json"`），不缓冲整份文档。

```json
{
  "format": "fnos-pikpak-share-cache",
  "version": 1,
  "exported_at": "2026-12-08T12:00:00Z",
  "shares": [
    {
      "share_id": "VO…",
      "title": "…",
      "owner": "…",
      "indexed_at": "…",
      "dirs": [
        {
          "folder_id": "",
          "fetched_at": "…",
          "complete": true,
          "item_count": 3,
          "items": [
            {"id":"…","parent_id":"","name":"…","kind":"drive#file","size":123,
             "category":"VIDEO","mime_type":"video/mp4","modified_time":"…",
             "phase":"PHASE_TYPE_COMPLETE","restored":false,"favorited":false}
          ]
        }
      ]
    }
  ]
}
```

- 不含访问码、pass token、账号 id、任何密钥。

**导入** `POST /api/share-cache/import`
- Body 为上述 JSON，上限 256 MiB；校验 `format`/`version`，未知版本拒绝。
- 流式解码 `shares[]`；每个目录一个事务。合并规则：仅当导入的 `fetched_at` 比库里同目录新时才替换该目录条目与目录行；否则跳过并计数。分享状态同理取较新的 `indexed_at`。
- 导入所有分享块，包括当前收藏夹里还没有的分享：只写缓存行，**不创建收藏、不改收藏列表**。这样的行在搜索里不可见（搜索 JOIN `share_favorites`），等用户之后收藏同一分享时立即变为可搜索；这样导出的缓存可以独立于收藏备份导入。
- 不触发自动重建，避免刚导入的新数据马上被爬取覆盖。
- 返回 `{shares, dirs, entries, skipped}`。
- 导入到当前 uid；文件里的来源 uid 不参与。

**设置页卡片**（`Settings.tsx`）
- 标题「分享索引缓存」。显示：已索引分享数、目录数、文件条目数、最近索引时间。
- 按钮：导出缓存、导入缓存（隐藏 file input，读文本后提交）、立即重建索引、清空缓存（确认后 `DELETE /api/share-cache`）。
- 导入成功/失败、重建开始、清空完成都走现有通知中心。

### 6. 预览/完整播放按类型

- `files.ts` 新增 `isImage(f)`：`category === 'IMAGE'`、`mime_type` 以 `image/` 开头，或扩展名命中常见图片后缀；`fileKind` 的扩展名兜底同步补图片后缀。
- 预览/完整播放可用性：
  - 预览按钮：选中单个文件且为视频或图片时可用。
  - 完整播放按钮：仅选中单个视频时可用。
  - 其他类型：两个都禁用。
- 双击：
  - 目录 → 进入；
  - 视频 → 完整播放（现状）；
  - 图片 → 预览；
  - 其他 → 无操作。
- 图片预览 `ImageViewer`：
  - 复用播放器的全屏遮罩样式；中央 `img`（`object-fit: contain`），头部显示文件名与 `当前/总数`、下载链接、关闭。
  - 左右箭头在「当前显示列表里的图片」之间切换（正常浏览=当前目录图片；搜索=结果中的图片），首尾循环；键盘 `←`/`→` 切换、`Esc` 关闭；点击遮罩关闭。
  - 每次切换用 `share/file` 取签名 `stream_url` 加载；缓存本次浮窗会话里已取到的 URL，并预载左右相邻图片。
  - 图片走应用内浮窗，`播放器=IINA` 只对视频生效。
  - 加载失败显示错误文案，不自动关闭。
- 工具栏 title/aria 文案补充禁用原因（视频/图片可预览、图片不能完整播放）。

## API 汇总

| 方法 | 路径 | 用途 |
|---|---|---|
| GET | `/api/share` | 现有；收藏分享新鲜根缓存可直接响应（会话缺失先播种），`refresh=1` 强制走上游 |
| GET | `/api/share/files` | 现有；缓存优先，`refresh=1` 强制刷新 |
| GET | `/api/share-cache/search` | 全部分享 / 单分享子树搜索 |
| GET | `/api/share-cache/status` | 每个收藏分享的 `status`/`updated_at`、条目数、是否在爬、进度、`error`/`error_kind`/`next_retry_at` |
| POST | `/api/share-cache/rebuild` | 立即重新排队索引（可选 `share_id`；`mode=full\|resume`） |
| DELETE | `/api/share-cache` | 清空当前用户缓存 |
| GET | `/api/share-cache/export` | 流式导出 JSON |
| POST | `/api/share-cache/import` | 合并导入 JSON |

## 代码落点

- 新增 `internal/store/share_cache.go`：迁移后的读写、目录事务替换、列表、搜索、路径、导出/导入。
- 新增 `internal/httpapi/share_cache.go`（或 `routes_share_cache.go`）：worker、进度、搜索/状态/导出/导入路由。
- 改 `internal/httpapi/share_stats.go`：`shareTotals` 并入爬取器；保留元信息刷新逻辑。
- 改 `internal/httpapi/routes_share.go`：`/api/share`（含 `refresh=1` 与会话播种）、`/api/share/files` 缓存优先；删除收藏清缓存并取消爬取。
- 改 `internal/httpapi/video_prepare.go`、`internal/httpapi/routes_video_favorites.go`、`internal/httpapi/routes_share.go`（restore）：成功后更新对应缓存条目的 `restored`/`favorited` 徽标。
- 改 `internal/store/migrate.go`：追加上述迁移。
- 新增 `web/src/components/ImageViewer.tsx`、`web/src/components/ShareSearchResults.tsx`（名称可调整）。
- 改 `web/src/components/ShareBrowser.tsx`：去 localStorage 缓存；服务端搜索；初始路径；类型化预览/播放。
- 改 `web/src/components/FileTable.tsx`：状态列替换箭头列。
- 改 `web/src/pages/Favorites.tsx`：首页搜索改索引搜索、结果表、索引进度、定位打开。
- 改 `web/src/pages/VideoFavorites.tsx`、`web/src/pages/Settings.tsx`、`web/src/files.ts`、`web/src/i18n.ts`、`web/src/index.css`。
- 改 `web/src/App.tsx`：分享缓存退役后不再需要为它 `dropDirCache()`（我的文件仍用 dirCache，保留该调用）。

## 交给实现者的判断

- 具体的 Go 函数拆分、worker 的 channel/锁实现、批量插入方式。
- 搜索结果表的列宽与移动端折行；`ImageViewer` 的过渡动画细节。
- 流式导入的逐 share 解码细节与批大小。
- 索引进度在收藏夹工具栏的具体位置（不新增常驻大块布局）。
- 导出文件名日期格式沿用备份的 `YYYYMMDD`。

## 验证

**Go 测试**
- store：目录事务替换、时间戳守卫、条目 UPSERT（文件移目录）、条目列表、跨分享搜索、子树搜索、LIKE 逃生、路径构建、导入较旧跳过/较新替换、导入未知分享不建收藏、删除收藏清缓存。
- httpapi：新鲜缓存零上游、缓存命中但会话缺失时先播种、过期后台排队、无缓存抓取落库、打开收藏分享走缓存、`refresh=1` 强制上游、爬取写树并更新统计、访问码分享可爬、页数上限置 `truncated` 且 24h 内不再重排、失败 1h 退避、force 重建真的重新抓取、清空/删除收藏取消在跑爬取、完整爬取修剪消失目录、徽标更新路径（restore / prepare / 收藏/取消收藏）、导出/导入 round-trip、`share-cache/status` 进度。
- 现有 `share_stats_test.go` 按新爬取器调整，不保留对 `shareTotals` 的旧假设。

**前端测试**
- `isImage` / `fileKind` 图片后缀兜底。
- 预览模式判定（视频/图片/其他）、图片列表导航（首尾循环、搜索态取结果图片）。
- 搜索路径相对化、`initialPath` 与跳级根的合并。
- `npm run build`、`npm test`、`npm run lint`。

**手动检查**
- 列表：目录无箭头；有/无徽标的行类型图标对齐。
- 首次打开收藏夹：进度提示出现、逐分享完成；搜索在索引完成后覆盖所有收藏。
- 进入深层目录搜索：命中本层与多层子孙；双击目录结果定位正确；清空恢复目录。
- 首页搜索：跨分享结果正确；双击文件定位到所在目录（含单目录跳级分享）。
- 导出→清空→导入：搜索与浏览恢复；较旧导入不覆盖较新缓存。
- 图片预览：左右/键盘切换、首尾循环、Esc/遮罩关闭；完整播放按钮对图片禁用；双击图片=预览；其他类型两个按钮都禁用。
- 视频预览/完整播放、IINA 设置行为不变。

## 风险

- **首次索引很重**：收藏多、分享大时后台会持续请求 PikPak。用全局串行、24h 阈值、页数/时长上限、进度提示缓解；用户可随时清空缓存。
- **缓存可能陈旧**：最长 24 小时。搜索/浏览会提示索引时间与「可能不完整」，避免把旧结果当成实时真相。
- **DB 增长**：条目只随收藏规模增长；删除收藏即清理，设置页可导出/清空。
- **导入大文件**：256 MiB 上限 + 流式解码；失败按目录事务回滚，不破坏已有缓存。
- **会话缺失**：缓存命中时服务端可能没有 pass token；沿用现有 `share_session_missing` → 强制重开的兜底，不新增协议。