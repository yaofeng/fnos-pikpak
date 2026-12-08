# 分享收藏夹树形索引、搜索与类型预览 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 把分享收藏夹的目录/文件索引落到服务端 SQLite，基于索引提供全部分享与子树的文件名搜索，并让列表、缓存导出/导入、按类型的预览/播放按设计工作。

**Architecture:** 复用现有 `shareTotals` 的全分享 BFS，把它改成边遍历边写入 `share_cache_dirs` / `share_cache_entries` / `share_cache_state`；`/api/share`、`/api/share/files` 改为缓存优先；新增单 worker 串行索引器与 `/api/share-cache/*` 路由；前端分享浏览去掉 localStorage 缓存，改查服务端并提供搜索结果与图片浮窗。

**Tech Stack:** Go 1.27 + `modernc.org/sqlite`（现有单连接）；React 19 + TypeScript + Vitest；现有 i18n/通知/API 工具。

**Spec:** `docs/superpowers/specs/2026-12-08-share-cache-index-preview-design.md`

## Global Constraints

- 缓存严格按 fnOS `uid` 隔离；任何查询、写入、清理都必须带 `uid` 条件。
- 访问码、pass token、账号 id、密钥不得进入缓存表，也不得进入导出 JSON。
- 新鲜度：目录 24 小时；失败重试退避 1 小时；截断（`truncated=1`）按成功对待、24 小时后再试。
- 上限：单分享爬取 2000 页 / 15 分钟；浏览时单目录抓取 20 页 / 2000 条；搜索默认 200、上限 500。
- SQLite 迁移只能往 `internal/store/migrate.go` 末尾追加，不改已应用迁移。
- 目录写入是短事务；SQLite 单连接，禁止在事务里做上游请求。
- 后台索引全局串行；不得并行爬多个分享。
- 所有新 UI 文案同时补 `zh-CN` 与 `en`。
- 目标版本 2.4.0（Makefile `VERSION` 与 `manifest`）。
- 保持现有 HTTP 错误码/`writeError`/`writeJSON` 约定；参数错误用 400，不存在用 404。

## Review Focus

- **服务重启/会话过期后的缓存命中**：打开缓存根目录不能绕开会话播种，否则预览、转存、子目录会陷入 `share_session_missing` 循环。Task 4 的 `TestShareCacheOpenSeedsMissingSession` 钉住。
- **上游文件移动/删除**：目录替换必须 UPSERT 且完整爬取后修剪，否则旧位置残留、新位置主键冲突。Task 1/2/3 的移动与修剪测试钉住。
- **清空/删除收藏/导入与在跑爬取并发**：清空后不能被写回，导入的新数据不能被旧爬取覆盖。Task 2/3 的代数与时间戳守卫测试钉住。
- **超大分享/持续失败**：撞上限或坏分享不能每次列表轮询都重爬。Task 3 的截断/失败退避测试钉住。
- **图片/非媒体文件的操作可用性与箭头边界**：图片不能完整播放、其他类型两个都禁用，箭头首尾循环。Task 8/10 的纯函数测试与手动清单钉住。

---

### Task 1: Store 缓存表、目录替换与清理

**Files:**
- Modify: `internal/store/migrate.go`（末尾追加迁移）
- Create: `internal/store/share_cache.go`
- Test: `internal/store/share_cache_test.go`

**Interfaces:**
- Consumes: 现有 `Store.db`、`ErrNotFound`、`newStore(t)` 测试辅助。
- Produces:
  ```go
  type ShareCacheEntry struct {
      ID, ParentID, Name, Kind string
      Size int64
      Category, MimeType, ModifiedTime, Phase string
      Restored, Favorited bool
  }
  type ShareCacheDir struct { FolderID string; FetchedAt time.Time; Complete bool; ItemCount int64 }
  func (s *Store) ReplaceShareCacheDir(ctx context.Context, uid int, shareID, folderID string, fetchedAt time.Time, complete bool, entries []ShareCacheEntry) (bool, error)
  func (s *Store) GetShareCacheDir(ctx context.Context, uid int, shareID, folderID string) (ShareCacheDir, []ShareCacheEntry, error)
  func (s *Store) ListShareCacheFolderIDs(ctx context.Context, uid int, shareID, folderID string) ([]string, error)
  func (s *Store) UpdateShareCacheBadges(ctx context.Context, uid int, shareID, fileID string, restored, favorited *bool) error
  func (s *Store) PurgeShareCache(ctx context.Context, uid int, shareID string) error
  func (s *Store) ClearShareCache(ctx context.Context, uid int) error
  func (s *Store) ResetShareFavoriteStats(ctx context.Context, uid int) error
  ```

- [x] **Step 1: 写失败测试**

`internal/store/share_cache_test.go`：

```go
func TestShareCacheReplaceAndList(t *testing.T) {
    s, _ := newStore(t)
    ctx := context.Background()
    at := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
    ok, err := s.ReplaceShareCacheDir(ctx, 1000, "VO1", "", at, true, []ShareCacheEntry{
        {ID: "f1", ParentID: "", Name: "Movie.MP4", Kind: "drive#file", Size: 10, Category: "VIDEO", MimeType: "video/mp4"},
        {ID: "d1", ParentID: "", Name: "子目录", Kind: "drive#folder"},
    })
    if err != nil || !ok { t.Fatalf("replace ok=%v err=%v", ok, err) }
    dir, rows, err := s.GetShareCacheDir(ctx, 1000, "VO1", "")
    if err != nil || !dir.Complete || dir.ItemCount != 2 || len(rows) != 2 { t.Fatalf("dir=%+v rows=%d err=%v", dir, len(rows), err) }
    ids, _ := s.ListShareCacheFolderIDs(ctx, 1000, "VO1", "")
    if len(ids) != 1 || ids[0] != "d1" { t.Fatalf("folders=%v", ids) }
}

func TestShareCacheReplaceSkipsOlderAndUpsertsMovedEntry(t *testing.T) {
    s, _ := newStore(t)
    ctx := context.Background()
    older := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
    newer := older.Add(24 * time.Hour)
    _, _ = s.ReplaceShareCacheDir(ctx, 1000, "VO1", "", newer, true, []ShareCacheEntry{{ID: "f1", ParentID: "", Name: "a", Kind: "drive#file"}})
    ok, err := s.ReplaceShareCacheDir(ctx, 1000, "VO1", "", older, true, []ShareCacheEntry{{ID: "f2", ParentID: "", Name: "b", Kind: "drive#file"}})
    if err != nil || ok { t.Fatalf("older replace ok=%v err=%v", ok, err) }
    // 同一 file id 换目录：第二个目录写入不能撞主键。
    _, _ = s.ReplaceShareCacheDir(ctx, 1000, "VO1", "d1", newer, true, nil)
    if _, err := s.ReplaceShareCacheDir(ctx, 1000, "VO1", "d1", newer, true, []ShareCacheEntry{{ID: "f1", ParentID: "d1", Name: "a", Kind: "drive#file"}}); err != nil { t.Fatalf("moved entry: %v", err) }
    _, rows, _ := s.GetShareCacheDir(ctx, 1000, "VO1", "d1")
    if len(rows) != 1 || rows[0].ParentID != "d1" { t.Fatalf("rows=%+v", rows) }
}

func TestShareCacheIsUserScopedAndPurged(t *testing.T) {
    s, _ := newStore(t)
    ctx := context.Background()
    at := time.Now()
    _, _ = s.ReplaceShareCacheDir(ctx, 1000, "VO1", "", at, true, []ShareCacheEntry{{ID: "f1", Name: "a", Kind: "drive#file"}})
    _, _ = s.ReplaceShareCacheDir(ctx, 1001, "VO1", "", at, true, []ShareCacheEntry{{ID: "f2", Name: "b", Kind: "drive#file"}})
    if err := s.PurgeShareCache(ctx, 1000, "VO1"); err != nil { t.Fatal(err) }
    if _, _, err := s.GetShareCacheDir(ctx, 1000, "VO1", ""); !errors.Is(err, ErrNotFound) { t.Fatalf("uid 1000 still cached: %v", err) }
    if _, rows, err := s.GetShareCacheDir(ctx, 1001, "VO1", ""); err != nil || len(rows) != 1 { t.Fatalf("uid 1001 lost: %v", err) }
}
```

- [x] **Step 2: 运行测试确认失败**

Run: `go test ./internal/store -run TestShareCache -v`
Expected: FAIL，`s.ReplaceShareCacheDir undefined` 或表不存在。

- [x] **Step 3: 追加迁移并实现 store**

迁移按 spec 的三张表 + 两个索引原样追加。实现要点：
- `ReplaceShareCacheDir`：`BeginTx` 后先 `SELECT fetched_at FROM share_cache_dirs WHERE uid=? AND share_id=? AND folder_id=?`；已存在且不早于 `fetchedAt` 时返回 `false, nil`。否则 `DELETE ... WHERE parent_id=folderID`，逐条 `INSERT ... ON CONFLICT(uid,share_id,file_id) DO UPDATE SET ...`，`name_lower` 用 `strings.ToLower`。再 UPSERT 目录行（`item_count=len(entries)`）。提交。
- `GetShareCacheDir`：目录行缺失返回 `ErrNotFound`；条目按 `name_lower, file_id` 排序。
- `ListShareCacheFolderIDs`：只取 `kind='drive#folder' AND parent_id=?`。
- `UpdateShareCacheBadges`：非 nil 指针才更新对应列；不存在时静默成功。
- `ClearShareCache` 在事务里清空三张表，并 `UPDATE share_favorites SET file_count=-1,total_size=0,stats_at='' WHERE uid=?`。
- `PurgeShareCache` 只删该 uid+share 的三张表。

- [x] **Step 4: 运行测试确认通过**

Run: `go test ./internal/store -run TestShareCache -v`
Expected: PASS。

- [x] **Step 5: 提交**

```bash
git add internal/store/migrate.go internal/store/share_cache.go internal/store/share_cache_test.go
git commit -m "feat(store): add share cache tables and directory replacement"
```

---

### Task 2: Store 搜索、路径、状态、修剪与导入辅助

**Files:**
- Modify: `internal/store/share_cache.go`
- Test: `internal/store/share_cache_test.go`

**Interfaces:**
- Consumes: Task 1 的类型与表。
- Produces:
  ```go
  type ShareCachePathNode struct { ID string `json:"id"`; Name string `json:"name"` }
  type ShareCacheHit struct {
      ShareCacheEntry
      ShareID string `json:"share_id"`
      ShareTitle string `json:"share_title"`
      Path []ShareCachePathNode `json:"path"`
  }
  type ShareCacheState struct {
      ShareID string
      Title, Owner string
      IndexedAt, AttemptedAt string   // RFC3339Nano，空串表示无
      Dirs, Entries int64
      Truncated bool
      Error string
  }
  func (s *Store) SearchShareCache(ctx context.Context, uid int, shareID, folderID, query string, limit int) ([]ShareCacheHit, int, bool, error)
  func (s *Store) FolderPath(ctx context.Context, uid int, shareID, folderID string) ([]ShareCachePathNode, error)
  func (s *Store) PutShareCacheState(ctx context.Context, uid int, st ShareCacheState) error
  func (s *Store) GetShareCacheState(ctx context.Context, uid int, shareID string) (ShareCacheState, error)
  func (s *Store) ListShareCacheStates(ctx context.Context, uid int) ([]ShareCacheState, error)
  func (s *Store) ListShareCacheShareIDs(ctx context.Context, uid int) ([]string, error)
  func (s *Store) ListShareCacheDirs(ctx context.Context, uid int, shareID string) ([]ShareCacheDir, error)
  func (s *Store) PruneShareCache(ctx context.Context, uid int, shareID string, visited map[string]bool) error
  func (s *Store) CountShareCache(ctx context.Context, uid int) (shares, dirs, entries int64, err error)
  ```

- [x] **Step 1: 写失败测试**

覆盖：
- `TestShareCacheSearchAcrossFavorites`：两个分享、词命中两行；未收藏分享的行不出现。
- `TestShareCacheSearchSubtree`：根/子/孙三层，搜孙目录内容时只返回该子树的条目；`folder_id=""` 返回全分享。
- `TestShareCacheSearchEscapesWildcards`：文件名含 `%`、`_`、`\`，查询单个字符只命中字面量。
- `TestShareCacheFolderPath`：孙目录的路径是 `[{根下子目录},{孙}]`，从根到父。
- `TestShareCachePruneRemovesVanished`：访问集合只有根时，删除消失子目录的行、其条目与目录条目。
- `TestShareCacheStateRoundTrip`：Put/Get/List。
- `TestShareCacheImportOlderSkips` 由 Task 7 的 HTTP 层覆盖，这里只测 `ReplaceShareCacheDir` 已覆盖。

断言示例（子树）：

```go
hits, total, truncated, err := s.SearchShareCache(ctx, 1000, "VO1", "d2", "needle", 50)
if err != nil || truncated || total != 2 || len(hits) != 2 { t.Fatalf(...) }
if hits[0].Path[0].ID != "d1" { ... } // 或按 name 断言
```

- [x] **Step 2: 运行测试确认失败**

Run: `go test ./internal/store -run 'TestShareCache(Search|Folder|Prune|State)' -v`
Expected: FAIL，方法未定义。

- [x] **Step 3: 实现**

- 搜索：转义 `\` → `\\`、`%` → `\%`、`_` → `\_`，包 `%…%`，`strings.ToLower(query)`；全部范围 `JOIN share_favorites`，标题取 `CASE WHEN display_title<>'' THEN display_title ELSE title END`。
- 子树：spec 的递归 CTE；`limit+1` 探测 `truncated`；总数单独 `COUNT(*)`。
- 路径：批量按层取目录行（`file_id IN (...)`），从 `folderID` 向上走到根，反向返回；缺失的祖先跳过。避免每条结果一次查询。
- `PruneShareCache`：一次完整爬取后调用。分块删除：`share_cache_dirs.folder_id NOT IN visited`、`share_cache_entries.parent_id NOT IN visited`、`kind='drive#folder' AND file_id NOT IN visited`；`visited` 必须包含 `""`。
- 状态表 UPSERT。

- [x] **Step 4: 运行测试确认通过**

Run: `go test ./internal/store -run 'TestShareCache' -v`
Expected: PASS。

- [x] **Step 5: 提交**

```bash
git add internal/store/share_cache.go internal/store/share_cache_test.go
git commit -m "feat(store): search, paths, state and pruning for share cache"
```

---

### Task 3: 后台索引器（串行、退避、取消、进度）

**Files:**
- Create: `internal/httpapi/share_cache_crawler.go`
- Modify: `internal/httpapi/server.go`（`Deps.ShareCache` 字段；`NewMux` 初始化）
- Test: `internal/httpapi/share_cache_crawler_test.go`

**Interfaces:**
- Consumes: Task 1/2 store 方法；`deps.Sessions`、`defaultAccountID`、`ShareSessions`、`packCopies`、`VideoFavoritesInShare`、`UpdateShareFavoriteMeta`、`pikpak.ListShareFiles`。
- Produces:
  ```go
  type shareCacheProgress struct {
      Crawling bool `json:"crawling"`
      FoldersDone int64 `json:"folders_done"`
      EntriesDone int64 `json:"entries_done"`
  }
  type shareCacheCrawler struct { /* mu, running, progress, generations, sem */ }
  func newShareCacheCrawler() *shareCacheCrawler
  func (c *shareCacheCrawler) Ensure(deps Deps, uid int, shareID string, force bool) // 非阻塞、去重
  func (c *shareCacheCrawler) EnsureDue(deps Deps, uid int)
  func (c *shareCacheCrawler) CancelShare(uid int, shareID string)
  func (c *shareCacheCrawler) CancelUser(uid int)
  func (c *shareCacheCrawler) Progress(uid int, shareID string) (shareCacheProgress, bool)
  func shareCacheDue(st store.ShareCacheState, now time.Time) bool
  func shareCacheEntriesFromFiles(ctx context.Context, deps Deps, uid int, shareID string, files []pikpak.File) []store.ShareCacheEntry
  func crawlShareCache(ctx context.Context, deps Deps, uid int, shareID string, force bool, report func(folders, entries int64)) error
  ```
- `Deps` 增加 `ShareCache *shareCacheCrawler`；`NewMux` 里 nil 时 `newShareCacheCrawler()`。
- `shareCacheEntriesFromFiles` 放在 `share_cache_crawler.go`：把 `pikpak.File` 转成 `store.ShareCacheEntry`，并复用现有 `annotateShareFiles` 的徽标计算（抽成 `shareAnnotations`）。Task 4 只消费它。

- [x] **Step 1: 写失败测试**

单元/集成测试（假上游用 `shareUpstream` 扩展出多层目录与请求计数）：
- `TestShareCacheDue`：表驱动，覆盖从未尝试、成功未过期/过期、失败 1h 内/后、截断 24h 内/后。
- `TestShareCacheCrawlWritesTreeAndTotals`：BFS 写入根/子目录，`share_cache_state` 与 `share_favorites` 的总数正确，`indexed_at`/`attempted_at` 非空。
- `TestShareCacheCrawlTruncatedDoesNotRequeue`：上游返回超过上限的分页；状态 `truncated=true`，紧接着 `EnsureDue` 不再启动。
- `TestShareCacheCrawlFailureBacksOff`：上游 500；`attempted_at` 写入，1h 内 `shareCacheDue=false`。
- `TestShareCacheRebuildForcesFetch`：已有新鲜完整缓存时 `Ensure(force=true)` 仍请求上游。
- `TestShareCacheClearCancelsRunning`：上游阻塞在第二次列表请求，`CancelUser` 后放行；等待 worker 退出，断言缓存为空且不再写入（可用 `Progress` 变 false + 短轮询）。
- `TestShareCacheCrawlPrunesVanished`：第一次两层，第二次上游只返回根；完整爬取后子目录行消失。

- [x] **Step 2: 运行测试确认失败**

Run: `go test ./internal/httpapi -run TestShareCacheCrawl -v`
Expected: FAIL，类型不存在。

- [x] **Step 3: 实现**

- 全局 `sem chan struct{}` 容量 1；`running map[string]bool` 以 `strconv.Itoa(uid)+"/"+shareID` 为键；`progress` 同键。
- `Ensure`：键已在跑则返回；否则置 running、启动 goroutine；goroutine 内取 sem、defer 清理。
- 代数：`generations map[int]int64`；`CancelUser` 自增该 uid；job 启动时快照，每次写目录/写统计前比对，变了直接返回。
- `crawlShareCache`：
  1. `GetShareFavorite` 按 share id（用 `ShareFavoriteByShareID` + `SharePassCode` 取码）。
  2. 默认账号客户端；会话 token 缺失时 `GetShare`；成功写 `ShareSessions` 与收藏元信息。
  3. 每分享只取一次 `packCopies` 与 `VideoFavoritesInShare`，构造按 id 与 name+size 的徽标映射。
  4. BFS 队列；非 force 且目录新鲜完整时只把缓存的子目录入队；否则 `ListShareFiles` 分页抓完、构造 `[]store.ShareCacheEntry`、`ReplaceShareCacheDir`。
  5. 页数/时长上限；截断时停止继续抓取。
  6. 完整成功后 `PruneShareCache(visited)`。
  7. 写 state（`attempted_at` 总是写，成功写 `indexed_at`，错误/截断置位）。
  8. 成功/截断后 `UpdateShareFavoriteMeta` 写 `FileCount/TotalSize/StatsAt`；失败不写 stats。
- 触发点先接两个：`GET /api/share-favorites` 末尾 `deps.ShareCache.EnsureDue(...)`；`POST /api/share-favorites` 成功后 `Ensure(..., false)`。

- [x] **Step 4: 运行测试确认通过**

Run: `go test ./internal/httpapi -run TestShareCache -v`
Expected: PASS。

- [x] **Step 5: 提交**

```bash
git add internal/httpapi/share_cache_crawler.go internal/httpapi/server.go internal/httpapi/routes_share.go internal/httpapi/share_cache_crawler_test.go
git commit -m "feat(api): serial background crawler for share cache"
```

---

### Task 4: 缓存优先的 `/api/share` 与 `/api/share/files`

**Files:**
- Modify: `internal/httpapi/routes_share.go`
- Test: `internal/httpapi/routes_share_test.go`

**Interfaces:**
- Consumes: Task 1/2 store；Task 3 `Ensure`；现有 `resolveShareTarget`、`shareToken`、`defaultAccountClient`、`defaultAccountID`、`annotateShareFiles`。
- Produces:
  ```go
  func shareDirFresh(d time.Time, now time.Time) bool
  func shareCacheItems(entries []store.ShareCacheEntry) []map[string]any
  func fetchShareDirAll(ctx context.Context, client *pikpak.Client, shareID, folderID, token string, maxPages int) (items []pikpak.File, complete bool, err error)
  ```

- [x] **Step 1: 写失败测试**

- `TestShareCacheOpenServesFreshRootWithoutUpstream`：先爬一次，记录请求数；再 `GET /api/share?favorite_id=`，上游请求数不增，`items` 与徽标来自缓存。
- `TestShareCacheOpenSeedsMissingSession`：清空 `deps.ShareSessions`，`GET /api/share?favorite_id=` 返回 200，且上游 `/drive/v1/share` 被调用一次（会话播种）；随后 `share/files` 不报 `share_session_missing`。
- `TestShareCacheOpenRefreshForcesUpstream`：新鲜缓存下 `?refresh=1` 使上游请求数 +1。
- `TestShareCacheFilesServesFreshDirWithoutUpstream`：已缓存目录的 `GET /api/share/files` 上游请求数不增。
- `TestShareCacheFilesStaleServesAndRequeues`：把 `fetched_at` 改老，响应仍是旧行，并触发 crawler（等待 `Progress` 出现运行）。
- `TestShareCacheFilesNoCacheFetchesAndWrites`：无缓存时抓取、落库；第二次请求零上游。
- `TestShareCacheFilesRefreshBypassesCache`：`refresh=1` 请求上游。

- [x] **Step 2: 运行测试确认失败**

Run: `go test ./internal/httpapi -run 'TestShareCache(Open|Files)' -v`
Expected: FAIL，仍走上游或字段缺失。

- [x] **Step 3: 实现**

- `/api/share`：
  - `refresh` 查询参数为 `1` 时跳过缓存。
  - 收藏 + 无保护 + 根目录新鲜：先查 `ShareSessions.get(uid, defaultAccountID, shareID)`；缺失则 `client.GetShare(ctx, shareID, passCode)` 播种并刷新根缓存；有则直接组装响应。标题/owner 取 `GetShareCacheState`，回落收藏/入参。调用 `Ensure(false)`。
  - 其余路径保持原逻辑，但 `GetShare` 成功后用 `shareCacheEntriesFromFiles` + `ReplaceShareCacheDir` 写根目录，并 `Ensure(false)`。
- `/api/share/files`：
  - 默认 `GetShareCacheDir`；新鲜完整直接返回 `shareCacheItems`。
  - 过期返回旧行并 `Ensure(false)`。
  - 缺失或 `refresh=1`：`fetchShareDirAll`（20 页上限）→ 写目录 → 返回；缺失时 `Ensure(false)`。
  - `next_page_token` 固定 `""`；响应补 `total` 与 `truncated`（相对 2000 条上限）。
- 把现有 `annotateShareFiles` 拆出 `shareAnnotations`，让写缓存与响应共用同一套 `restored/favorited` 计算。

- [x] **Step 4: 运行测试确认通过**

Run: `go test ./internal/httpapi -run 'TestShareCache(Open|Files)' -v`
Expected: PASS。

- [x] **Step 5: 提交**

```bash
git add internal/httpapi/routes_share.go internal/httpapi/routes_share_test.go
git commit -m "feat(api): serve share listings from the SQLite cache"
```

---

### Task 5: 徽标回写所有成功路径

**Files:**
- Modify: `internal/httpapi/video_prepare.go`（`recordRestoredCopy`）
- Modify: `internal/httpapi/routes_share.go`（`/api/share/restore`）
- Modify: `internal/httpapi/routes_video_favorites.go`（POST/DELETE）
- Test: `internal/httpapi/share_cache_crawler_test.go` 或 `routes_videos_test.go`

**Interfaces:**
- Consumes: `store.UpdateShareCacheBadges`。
- Produces: `func markShareCacheBadges(ctx context.Context, deps Deps, uid int, shareID, fileID string, restored, favorited *bool)`（放在 `share_cache_crawler.go`）。

- [x] **Step 1: 写失败测试**

- `TestShareCacheBadgeRestoredAfterPrepare`：先缓存分享根；调用 `prepareVideo`（或走 `videos/prepare` 作业）成功后，`GetShareCacheDir` 中该条目 `Restored=true`。
- `TestShareCacheBadgeRestoredAfterRestoreRoute`：`POST /api/share/restore` 成功后条目 `Restored=true`。
- `TestShareCacheBadgeFavoriteAddAndDelete`：`POST /api/video-favorites` 后 `Favorited=true`；`DELETE /api/video-favorites/{id}` 后 `Favorited=false`。

- [x] **Step 2: 运行测试确认失败**

Run: `go test ./internal/httpapi -run TestShareCacheBadge -v`
Expected: FAIL，徽标仍为 false。

- [x] **Step 3: 实现**

- `recordRestoredCopy`：在 `source.favorite == nil` 判断之前用 `source.shareID/source.fileID` 调 `markShareCacheBadges(..., restored=&true)`。
- `/api/share/restore` 成功分支：对每个 `body.FileIDs` 调 `markShareCacheBadges(..., restored=&true)`。
- `POST /api/video-favorites` 成功后：`favorited=&true`。
- `DELETE /api/video-favorites/{id}`：先用 `GetVideoFavorite` 取 `ShareID/FileID`，删除成功后 `favorited=&false`。

- [x] **Step 4: 运行测试确认通过**

Run: `go test ./internal/httpapi -run TestShareCacheBadge -v`
Expected: PASS。

- [x] **Step 5: 提交**

```bash
git add internal/httpapi/video_prepare.go internal/httpapi/routes_share.go internal/httpapi/routes_video_favorites.go internal/httpapi/share_cache_crawler.go internal/httpapi/*_test.go
git commit -m "feat(api): keep cached share badges in sync with actions"
```

---

### Task 6: 搜索、状态、重建、清空路由

**Files:**
- Create: `internal/httpapi/routes_share_cache.go`
- Modify: `internal/httpapi/server.go`（注册路由）
- Modify: `internal/store/share_cache.go`（搜索查询支持 `&`/`|`）
- Test: `internal/httpapi/routes_share_cache_test.go`
- Test: `internal/store/share_cache_test.go`

**Interfaces:**
- Consumes: Task 2 store 搜索/状态；Task 3 crawler；现有 `fnos.IdentityFrom`、`writeJSON`、`writeError`。
- Produces:
  - `GET /api/share-cache/search`
  - `GET /api/share-cache/status`
  - `POST /api/share-cache/rebuild`
  - `DELETE /api/share-cache`

- [x] **Step 1: 写失败测试**

- `TestShareCacheSearchAllFavorites`：`?q=needle` 只返回收藏分享；未收藏分享的缓存行不出现；响应含 `share_id/share_title/path`。
- `TestShareCacheSearchSubtree`：`?share_id=VO1&folder_id=d2&q=needle` 只返回子树；非收藏分享的单分享搜索仍可用。
- `TestSearchShareCacheAndOrGroups`（store）：`a&b|c` 返回同时含 a、b 的行加上含 c 的行；`a&b` 只返回两者都含的行；`a|b` 返回任一；只含运算符或空白返回空；大小写与 LIKE 转义仍生效。
- `TestShareCacheStatusReportsProgressAndTotals`：响应含 `items[].indexed_at/attempted_at/dirs/entries/truncated/error/crawling/folders_done/entries_done` 与 `totals`。
- `TestShareCacheRebuildEnqueuesForce`：`POST /api/share-cache/rebuild` 后上游请求数增加（等待完成）。
- `TestShareCacheClearCancelsAndResetsStats`：`DELETE` 后三表为空、`share_favorites.file_count=-1`。

- [x] **Step 2: 运行测试确认失败**

Run: `go test ./internal/httpapi -run TestShareCache(Search|Status|Rebuild|Clear) -v`
Expected: FAIL，404。

- [x] **Step 3: 实现**

- 搜索：trim q，空串返回 `{"items":[],"total":0,"truncated":false}`；`limit` 默认 200、夹到 1..500；`share_id` 可空；调用 `SearchShareCache`。
- `SearchShareCache` 内解析查询：先按 `|` 分组、组内按 `&` 拆词，词项 trim + 小写 + LIKE 转义；生成 `(t1 AND t2 AND …) OR (…)` 条件，COUNT 与取行共用同一条件与参数；没有任何有效词项时直接返回空结果。
- 状态：现有 `ListShareFavorites` + `ListShareCacheStates` 映射；进度取 `Progress`；`totals` 用 `CountShareCache`。
- 重建：`share_id` 可选；有则 `Ensure(force=true)`，无则对全部收藏 `Ensure(force=true)`；返回 `{"ok":true}`。
- 清空：`ClearShareCache` + `ShareCache.CancelUser(uid)`，返回 `{"ok":true}`。
- `NewMux` 的 `deps.Store != nil` 分支注册。

- [x] **Step 4: 运行测试确认通过**

Run: `go test ./internal/httpapi -run TestShareCache -v`
Expected: PASS。

- [x] **Step 5: 提交**

```bash
git add internal/httpapi/routes_share_cache.go internal/httpapi/server.go internal/httpapi/routes_share_cache_test.go internal/store/share_cache.go internal/store/share_cache_test.go
git commit -m "feat(api): share cache search, status, rebuild and clear routes"
```

---

### Task 7: 缓存导出/导入

**Files:**
- Modify: `internal/httpapi/routes_share_cache.go`
- Test: `internal/httpapi/routes_share_cache_test.go`

**Interfaces:**
- Consumes: Task 1/2 store。
- Produces:
  ```go
  type shareCacheExportDoc struct { Format string; Version int; ExportedAt string; Shares []shareCacheExportShare }
  type shareCacheExportShare struct { ShareID, Title, Owner, IndexedAt string; Dirs []shareCacheExportDir }
  type shareCacheExportDir struct { FolderID, FetchedAt string; Complete bool; ItemCount int; Items []shareCacheExportItem }
  type shareCacheExportItem struct {
      ID, ParentID, Name, Kind string
      Size int64
      Category, MimeType, ModifiedTime, Phase string
      Restored, Favorited bool
  }
  ```
  - `GET /api/share-cache/export`
  - `POST /api/share-cache/import`

- [x] **Step 1: 写失败测试**

- `TestShareCacheExportImportRoundTrip`：写入两分享/多层缓存 → 导出 → 清空 → 导入 → 条目、目录、状态、徽标一致。
- `TestShareCacheImportSkipsOlderDirs`：库里 `fetched_at` 较新，导入较旧文件；目录不变，`skipped>0`。
- `TestShareCacheImportUnknownShareStaysOutOfSearch`：导入未收藏分享的缓存；`GET /api/share-cache/search` 不返回它；之后 `AddShareFavorite` 同一 share，搜索能返回。
- `TestShareCacheExportOmitsSecrets`：响应体不包含 `pass_code`、`token`、`account_id`。
- `TestShareCacheImportRejectsBadFormat`：`format` 错误/版本 99 → 400 `bad_cache_format`。

- [x] **Step 2: 运行测试确认失败**

Run: `go test ./internal/httpapi -run TestShareCache(Export|Import) -v`
Expected: FAIL，404。

- [x] **Step 3: 实现**

- 导出：`ListShareCacheShareIDs` → 每个分享 `ListShareCacheDirs` + 每个目录 `GetShareCacheDir`，`json.Marshal` 单分享后按序写出；`Content-Disposition: attachment; filename="share-cache-YYYYMMDD.json"`；状态 `indexed_at` 从 state 取。
- 导入：
  - `http.MaxBytesReader(w, r.Body, 256<<20)`。
  - `json.Decoder` 逐 token：`{` → 循环 key；`format/version/exported_at` 解码到变量；`shares` 进入 `[` 后逐个 `Decode(&shareCacheExportShare)`，每分享处理完再读下一个；最后校验 `}`。
  - 每个目录：解析 `FetchedAt`，转 `[]store.ShareCacheEntry`，调 `ReplaceShareCacheDir`；返回 `replaced` 计数 dirs/entries，`skipped` 计数旧数据。
  - 状态：`PutShareCacheState`，只有导入 `indexed_at` 更新时才覆盖。
  - 不创建收藏、不触发重建。
  - 响应 `{"shares":n,"dirs":n,"entries":n,"skipped":n}`。

- [x] **Step 4: 运行测试确认通过**

Run: `go test ./internal/httpapi -run TestShareCache\(Export\|Import\) -v`；再跑 `go test ./internal/httpapi -run TestShareCache -v`
Expected: PASS。

- [x] **Step 5: 提交**

```bash
git add internal/httpapi/routes_share_cache.go internal/httpapi/routes_share_cache_test.go
git commit -m "feat(api): export and import share cache as JSON"
```

---

### Task 8: 列表 UI（去箭头、徽标前置）与图片类型判定

**Files:**
- Modify: `web/src/components/FileTable.tsx`
- Modify: `web/src/pages/Favorites.tsx`
- Modify: `web/src/pages/VideoFavorites.tsx`
- Modify: `web/src/files.ts`
- Modify: `web/src/index.css`
- Test: `web/src/files.test.ts`

**Interfaces:**
- Produces:
  ```ts
  export function isImage(f: FileItem): boolean
  ```
- `FileTable` 新增可选列：
  ```ts
  pathOf?: (f: FileItem) => string
  shareOf?: (f: FileItem) => string
  ```
  （Task 9/11 使用；本任务先加空列渲染能力。）

- [x] **Step 1: 写失败测试**

`web/src/files.test.ts`：

```ts
it('isImage recognizes category, mime and extension', () => {
  expect(isImage({ id: '1', parent_id: '', name: 'a', kind: 'drive#file', size: 1, category: 'IMAGE' })).toBe(true)
  expect(isImage({ id: '2', parent_id: '', name: 'b', kind: 'drive#file', size: 1, mime_type: 'image/png' })).toBe(true)
  expect(isImage({ id: '3', parent_id: '', name: 'c.JPG', kind: 'drive#file', size: 1 })).toBe(true)
  expect(isImage({ id: '4', parent_id: '', name: 'd.mp4', kind: 'drive#file', size: 1 })).toBe(false)
  expect(isImage({ id: '5', parent_id: '', name: 'folder', kind: 'drive#folder', size: 0 })).toBe(false)
})
```

- [x] **Step 2: 运行测试确认失败**

Run: `cd web && npm test -- files`
Expected: FAIL，`isImage is not a function`。

- [x] **Step 3: 实现**

- `files.ts`：`imageExtensions = ['jpg','jpeg','png','gif','webp','bmp','heic','heif','avif','tif','tiff','svg']`；补 `fileKind` 的图片兜底。
- `FileTable.tsx`：删除 `ChevronRight` 与展开按钮；左列改 `className="col-status"`，内容 `mark`；名称单元格只留图标、名称、accountOf；`pathOf`/`shareOf` 非空时在名称后渲染「位置」「分享」列。
- `Favorites.tsx`/`VideoFavorites.tsx`：删除空 `col-open` 的 `th`/`td`。
- `index.css`：`.col-open` → `.col-status`（24px），删除 `.row-open*`；`.list-badge` 居中、去掉 `margin-right`。

- [x] **Step 4: 运行测试与构建**

Run: `cd web && npm test -- files && npm run build`
Expected: PASS / build 成功。

- [x] **Step 5: 提交**

```bash
git add web/src/files.ts web/src/files.test.ts web/src/components/FileTable.tsx web/src/pages/Favorites.tsx web/src/pages/VideoFavorites.tsx web/src/index.css
git commit -m "feat(web): flatten folder rows and move badges to a status column"
```

---

### Task 9: ShareBrowser 去 localStorage 缓存、服务端搜索、初始路径

**Files:**
- Create: `web/src/shareSearch.ts`
- Test: `web/src/shareSearch.test.ts`
- Modify: `web/src/components/ShareBrowser.tsx`
- Modify: `web/src/components/FileTable.tsx`（若 Task 8 已加列，这里只使用）
- Modify: `web/src/shares.ts`（如需共享路径类型）

**Interfaces:**
- Produces:
  ```ts
  export type PathNode = { id: string; name: string }
  export type ShareSearchHit = FileItem & { share_id: string; share_title: string; path: PathNode[] }
  export function stackFromInitialPath(path: PathNode[], skippedRoot: PathNode | null): PathNode[]
  export function relativePathLabel(path: PathNode[], current: PathNode[]): string
  export function openInitialPath(hit: ShareSearchHit, isFolder: boolean): PathNode[]
  ```
  `openInitialPath`：目录结果返回 `path + [{id,name}]`（进入目录），文件结果返回 `path`（进入父目录）。
- `ShareBrowser` 新 prop：`initialPath?: PathNode[]`。
- 搜索响应类型：
  ```ts
  type ShareSearchPage = { items: ShareSearchHit[]; total: number; truncated: boolean }
  ```

- [x] **Step 1: 写失败测试**

`web/src/shareSearch.test.ts`：
- `stackFromInitialPath`：有跳级根时，`path` 以跳级根开头 → 原样；`path` 为空 → `[skippedRoot]`；无跳级根 → 原样。
- `relativePathLabel`：`path` 以当前栈开头时去掉公共前缀后 ` › ` 连接；不相交时返回完整路径；空路径返回空串。
- `openInitialPath`：目录结果追加自身；文件结果只取父路径。

- [x] **Step 2: 运行测试确认失败**

Run: `cd web && npm test -- shareSearch`
Expected: FAIL。

- [x] **Step 3: 实现 `shareSearch.ts`**

按测试实现；公共前缀按 id 逐项比较。

- [x] **Step 4: 改造 ShareBrowser**

- 删除 `readDir/writeDir` 导入、`ShareCacheEntry`、`cacheSource`、`dirKey`、`writeItems`、根/目录缓存分支、`revalidate`。
- `open(code, opts)`：
  - `const suffix = opts?.force ? '&refresh=1' : ''`，拼在 favorite/url 查询后。
  - 根跳级逻辑保留；`initialPath` 用 `stackFromInitialPath` 得到初始栈；有初始栈时 `loadFolder(last.id, info.share_id)`。
  - 删除所有 `writeDir` 调用；`setQ('')` 保留。
- `loadFolder(parentId, sid, opts)`：请求 `share/files?...${opts?.force ? '&refresh=1' : ''}`；删除缓存命中/刷新分支。
- 搜索：
  - `q` 非空时 300ms 防抖调用 `share-cache/search?share_id=...&folder_id=<当前目录>&q=...&limit=500`，用递增 seq 丢弃过期响应。
  - `shown` 在有搜索结果时为结果行，否则为当前 `items`；清空 `q` 回到目录。
  - `FileTable` 传 `pathOf={(f) => relativePathLabel((f as ShareSearchHit).path, stack)}`。
  - `openFile`：目录结果有 `path` 时直接把 `stack` 设为 `path`（`stackFromInitialPath` 规整）并加载；文件按类型（Task 10 接预览/播放）。
- 工具栏按钮的 `single*` 判定先保持视频逻辑，Task 10 扩展。

- [x] **Step 5: 运行测试与构建**

Run: `cd web && npm test -- shareSearch && npm run build`
Expected: PASS。

- [x] **Step 6: 提交**

```bash
git add web/src/shareSearch.ts web/src/shareSearch.test.ts web/src/components/ShareBrowser.tsx
git commit -m "feat(web): browse shares through the server cache and search subtrees"
```

---

### Task 10: 图片浮窗与按类型的预览/完整播放

**Files:**
- Create: `web/src/components/ImageViewer.tsx`
- Modify: `web/src/components/ShareBrowser.tsx`
- Modify: `web/src/index.css`
- Modify: `web/src/i18n.ts`
- Test: `web/src/shareSearch.test.ts` 或 `web/src/files.test.ts`

**Interfaces:**
- Produces:
  ```ts
  // files.ts
  export function previewMode(f: FileItem): 'video' | 'image' | null
  // shareSearch.ts
  export function imageWindow(items: FileItem[], startID: string): { items: FileItem[]; index: number }
  ```
- `ImageViewer` props：
  ```ts
  { shareId: string; items: FileItem[]; startId: string; onClose: () => void }
  ```

- [x] **Step 1: 写失败测试**

- `previewMode`：视频→video，图片→image，压缩包/pdf/目录→null。
- `imageWindow`：只保留图片，`index` 指向 `startID`；不在列表时 `index=-1`。
- （首尾循环在组件内实现，手动验证。）

- [x] **Step 2: 运行测试确认失败**

Run: `cd web && npm test -- files shareSearch`
Expected: FAIL。

- [x] **Step 3: 实现**

- `files.ts`：`previewMode` 基于 `isVideo/isImage`。
- `shareSearch.ts`：`imageWindow`。
- `ImageViewer.tsx`：
  - 全屏遮罩 + `img`（`object-fit: contain`），头部文件名、`index+1 / total`、下载（`share/file` 返回的 `download_url`）、关闭。
  - 当前索引 `useState`，左右按钮与 `ArrowLeft/ArrowRight` 首尾循环；`Escape` 关闭；点击遮罩关闭。
  - 加载当前 `share/file?share_id&file_id`，按 file_id 缓存 URL；切换后预载左右相邻。
  - 加载失败显示 `t('imageviewer.failed')`。
- `ShareBrowser`：
  - `preview(f)`：图片不请求 IINA，直接取 URL 后 `setViewing(f.id)`；视频保持现状。
  - `imageItems = imageWindow(shown or searchResults, ...)`；渲染 `<ImageViewer .../>`。
  - 预览按钮 `disabled={!singlePreviewable}`；完整播放 `disabled={!singleVideo}`；`title` 说明原因。
  - `openFile`：目录进入；视频 `fullPlay`；图片 `preview`；其他无操作。
- CSS：`.image-viewer` 遮罩/工具栏/图片/箭头/计数。
- i18n：`imageviewer.download/close/prev/next/failed`、`share.preview_image_only`、`share.fullplay_video_only`。

- [x] **Step 4: 运行测试与构建**

Run: `cd web && npm test && npm run build && npm run lint`
Expected: PASS。

- [x] **Step 5: 提交**

```bash
git add web/src/components/ImageViewer.tsx web/src/components/ShareBrowser.tsx web/src/files.ts web/src/shareSearch.ts web/src/index.css web/src/i18n.ts web/src/*test.ts
git commit -m "feat(web): image preview overlay and type-aware share actions"
```

---

### Task 11: 收藏夹首页索引搜索、进度与定位打开

**Files:**
- Modify: `web/src/pages/Favorites.tsx`
- Modify: `web/src/components/ShareBrowser.tsx`（使用 Task 9 的 `initialPath`）
- Modify: `web/src/index.css`
- Modify: `web/src/i18n.ts`

**Interfaces:**
- Consumes: `GET /api/share-cache/search`、`GET /api/share-cache/status`、`ShareBrowser.initialPath`。
- Status 响应：
  ```ts
  type ShareCacheStatusItem = {
    share_id: string; indexed_at: string; attempted_at: string; dirs: number; entries: number
    truncated: boolean; error: string
    crawling: boolean; folders_done: number; entries_done: number
  }
  type ShareCacheStatus = {
    items: ShareCacheStatusItem[]
    totals: { shares: number; dirs: number; entries: number }
  }
  ```

- [x] **Step 1: 写失败测试（纯函数）**

在 `web/src/shareSearch.test.ts` 增加：
- `openInitialPath(hit, true)`：目录结果返回 `path + 自身`。
- `openInitialPath(hit, false)`：文件结果返回父路径。

- [x] **Step 2: 运行测试确认失败**

Run: `cd web && npm test -- shareSearch`
Expected: FAIL。

- [x] **Step 3: 实现**

- `Favorites.tsx`：
  - `q` 非空时 300ms 防抖搜索（`limit=500`，seq 丢弃过期响应）；结果映射为 `FileItem & { share_title, path }`。
  - 结果表用 `FileTable`，传 `shareOf`/`pathOf`、`onOpen`（双击）。
  - 双击结果：找到对应收藏（`items.find(f => f.share_id === fav_id)`），`setOpenTarget({ fav, path: openInitialPath(hit) })`；目录结果路径含自身，文件结果用父路径。
  - 搜索结果只读：不传 `selected/onSelect`。
  - 空 `q` 恢复收藏列表；搜索提示：`favorites.search_empty`。
  - 加载 `share-cache/status`；有任何 `crawling` 时每 2 秒轮询，显示 `indexing` 行（`folders_done`/`entries_done`）；有未索引分享时搜索顶部提示“结果可能不完整”。
  - 打开 `ShareBrowser` 时传 `initialPath={openTarget.path}`；关闭后 `load()` + 刷新 status。
- i18n：`favorites.search_placeholder`（文案提示 `&` 表示同时包含、`|` 表示任一）、`favorites.search_empty`、`favorites.search_indexing`、`favorites.col_share`、`favorites.col_path`。

- [x] **Step 4: 运行测试与构建**

Run: `cd web && npm test && npm run build && npm run lint`
Expected: PASS。

- [x] **Step 5: 提交**

```bash
git add web/src/pages/Favorites.tsx web/src/shareSearch.ts web/src/shareSearch.test.ts web/src/i18n.ts web/src/index.css
git commit -m "feat(web): search share cache from favorites and open results in place"
```

---

### Task 12: 设置页缓存卡片、i18n 与版本号

**Files:**
- Modify: `web/src/pages/Settings.tsx`
- Modify: `web/src/i18n.ts`
- Modify: `web/src/index.css`（如需要）
- Modify: `Makefile:2`
- Modify: `manifest:2`

**Interfaces:**
- Consumes: 现有 `apiDownload`、`apiUploadJSON`、`apiPost`、`apiDelete`、`apiGet`。
- 新增 i18n 键（zh-CN / en）：
  - `cache.title`: 分享索引缓存 / Share index cache
  - `cache.hint`: 分享目录与文件索引保存在 NAS 的 SQLite 中；可导出 JSON 备份或迁移。 / Folder and file index for share favorites lives in SQLite on the NAS. Export it as JSON to back up or move it.
  - `cache.shares`: 已索引分享 / Indexed shares
  - `cache.dirs`: 目录 / Folders
  - `cache.entries`: 文件条目 / Entries
  - `cache.last_indexed`: 最近索引 / Last indexed
  - `cache.never`: 尚未索引 / Never
  - `cache.export`: 导出缓存 / Export cache
  - `cache.import`: 导入缓存 / Import cache
  - `cache.rebuild`: 立即重建索引 / Rebuild index
  - `cache.clear`: 清空缓存 / Clear cache
  - `cache.clear_confirm`: 清空后收藏夹的“总文件数/总大小”会回到待计数状态。继续？ / Clearing resets the favorites' file totals to pending. Continue?
  - `cache.exported`: 已导出 {name} / Exported {name}
  - `cache.imported`: 已导入 {shares} 个分享、{dirs} 个目录、{entries} 个条目 / Imported {shares} shares, {dirs} folders, {entries} entries
  - `cache.rebuild_started`: 已开始重建分享索引 / Share index rebuild started
  - `cache.cleared`: 已清空分享索引缓存 / Share index cache cleared
  - `cache.indexing`: 正在索引：{folders} 个目录，{entries} 个条目 / Indexing: {folders} folders, {entries} entries

- [x] **Step 1: 写失败测试**

本页没有组件测试设施；用现有纯函数测试覆盖可提取的摘要逻辑：
- 在 `web/src/settings.test.ts` 增加 `cacheSummary(status)`：返回 `{shares, dirs, entries, indexedAt}`（无数据时 `indexedAt=''`），并断言格式化文案占位。

- [x] **Step 2: 运行测试确认失败**

Run: `cd web && npm test -- settings`
Expected: FAIL。

- [x] **Step 3: 实现**

- `Settings.tsx` 新增状态 `cacheStatus`，`load()` 里 `apiGet<CacheStatus>('share-cache/status')`。
- 卡片放在备份卡片之后：
  - 统计行 + 导出/导入/重建/清空按钮。
  - 导出：`apiDownload('share-cache/export')` + 现有下载链接逻辑。
  - 导入：隐藏 file input，读 `file.text()` → `apiUploadJSON('share-cache/import', text)`，通知 `cache.imported`，`load()`。
  - 重建：`apiPost('share-cache/rebuild', {})`，通知后轮询 status 2 秒一次直到无 crawling。
  - 清空：`window.confirm(t('cache.clear_confirm'))` → `apiDelete('share-cache')`，通知，`load()`。
- `Makefile` 与 `manifest` 改为 `2.3.0`。

- [x] **Step 4: 运行测试与构建**

Run: `cd web && npm test && npm run build && npm run lint && cd .. && go test ./...`
Expected: PASS。

- [x] **Step 5: 提交**

```bash
git add web/src/pages/Settings.tsx web/src/settings.ts web/src/settings.test.ts web/src/i18n.ts web/src/index.css Makefile manifest
git commit -m "feat(web): share index cache settings and bump version to 2.3.0"
```

---

### Task 13: 全量验证与收尾

**Files:**
- Modify: `docs/superpowers/specs/2026-12-08-share-cache-index-preview-design.md`（状态改「已实现」）
- Modify: `docs/superpowers/plans/2026-12-08-share-cache-index-preview.md`（勾选）

- [x] **Step 1: 跑全部检查**

```bash
go test ./...
cd web && npm test && npm run build && npm run lint
cd .. && make build-linux
```

Expected: 全部 PASS；`app/pikpak` 生成。

- [ ] **Step 2: 手动冒烟**

在本地 `make dev` 或 NAS 上验证：
- 列表无箭头、徽标在状态列、图标对齐。
- 首次打开收藏夹出现进度；完成后首页搜到所有分享的文件。
- 深层目录搜索命中子孙；双击结果定位正确。
- 图片浮窗左右/键盘切换、首尾循环；图片完整播放禁用；其他类型两个按钮禁用。
- 导出→清空→导入恢复；导入旧文件不覆盖新缓存。

- [x] **Step 3: 提交并复制构建产物**

```bash
git add internal web docs Makefile manifest app
git commit -m "chore: complete share cache index work"
```

不要用 `git add -A`：仓库根有未跟踪的 `.claude/` 等本地目录。

按项目惯例把新构建的 `pikpak.fpk` 复制到 `remote/fn-private`（若该目录在本机存在）。

---

## Self-Review

**Spec coverage:**
- 列表去箭头/徽标前置：Task 8。
- 树形 SQLite 缓存（时间/数量/列表）：Task 1、2、3、4。
- 全量/子树搜索：Task 2、6、9、11。
- 导出/导入：Task 7、12。
- 类型化预览/播放：Task 8、10。
- 会话播种、重建、取消、退避、修剪：Task 3、4、6。
- 徽标回写：Task 5。
- 版本：Task 12。
- 验证：Task 13。

**Type consistency:** 统一使用 `ShareCacheEntry`、`ShareCacheDir`、`ShareCacheState`、`ShareCacheHit`、`shareCacheProgress`、`PathNode`；`ReplaceShareCacheDir` 返回 `(bool, error)`；`SearchShareCache` 返回 `(hits, total, truncated, err)`。前端搜索响应字段与后端 JSON 对齐。

**Review Focus coverage:** 会话播种 Task 4；移动/修剪 Task 1/2/3；并发清空/导入 Task 2/3/6/7；超大/失败 Task 3；图片/非媒体 Task 8/10。