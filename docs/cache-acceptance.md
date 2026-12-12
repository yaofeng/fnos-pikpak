# 缓存 v2 端到端验收（PPY-11 / 2.5.1）

缓存 v2 的收尾验收记录。PR-3…PR-8 合并时按 YaoFeng 2026-12-11 的决定跳过了逐 PR 的 NAS 人工复核，真机验证集中到这里，随 2.5.1 包一次性做。本文件分两部分：

- **开发容器上已经跑完的自动化证据**：构建、测试、500k 基准与各 PR 的定向用例。
- **必须在真实 NAS 上确认的清单**：只有真实上游、真实数据量与真实磁盘能做的那部分，逐条列出步骤和通过标准。

自动化部分可以复现；真机部分留空等 YaoFeng 填写。开发容器的毫秒数只用于量级，**不能当 NAS 的 SLA**（同 `docs/cache-baseline.md`）。

## 1. 验收对象与环境

| 项 | 值 |
|---|---|
| 代码 | `main`，PR-1…PR-8 全部合并（HEAD `21b6133`），本文件随 2.5.1 版本号提交 |
| 版本 | `2.5.1`（`Makefile` `VERSION` + `manifest` `version`） |
| 包 | `pikpak-2.5.1-x86.fpk`，tag `v2.5.1` |
| 机器 | 开发容器，Intel Xeon (Cascadelake)，16 vCPU，约 125.9 GiB 内存，linux/amd64 |
| 工具链 | Go 1.27.5、SQLite 3.54.1（`modernc.org/sqlite` v1.62.0）、Node 24 / npm 11 |

复现环境（直连 proxy.golang.org 会超时）：

```bash
curl -sSL https://golang.google.cn/dl/go1.27.5.linux-amd64.tar.gz | tar -xz
export PATH=$PWD/go/bin:$PATH
export GOPROXY=https://goproxy.cn,direct
cd web && npm install --registry=https://registry.npmmirror.com
```

## 2. 构建、测试与前端

命令与结果（2026-12-12，开发容器）：

| 命令 | 结果 |
|---|---|
| `go build ./...` | 通过 |
| `go vet ./...` | 通过 |
| `go test ./...` | 全部包通过（`internal/httpapi` 62.4s、`internal/store` 57.1s，其余 0.01–9.8s） |
| `go test -race ./internal/httpapi -run 'TestCacheExecutorResumeAfterKill\|TestCacheSchedulerDedupSingleTraversal\|TestCacheFairnessAcrossUsers\|TestCacheExecutorBudgetYieldsAndResumes'` | 4 项通过（4.8s） |
| `cd web && npx tsc -b` | 通过 |
| `cd web && npm test` | 30 个测试文件、318 项通过 |
| `make web`（随 `make fpk`） | 通过（Vite 构建成功） |
| `make fpk VERSION=2.5.1` | 通过，产物见第 6 节 |

## 3. 分 PR 自动化验收

表中用例都已在本次验收里重跑通过；`-v` 输出留在构建机日志里，命令可直接复现。

### 3.1 PR-2 独立缓存库与迁移（含遗留项）

| 场景 | 用例 | 结果 |
|---|---|---|
| 默认创建独立缓存库与 schema v2 | `TestCacheDBCreatesSchemaV2` | 通过 |
| 缓存写入不再落业务库 | `TestCacheDBWritesStayOutOfBusinessDB` | 通过 |
| 新库缺目录时回退旧表、不混库 | `TestCacheDBReadFallsBackToLegacy`、`TestCacheDBReadDoesNotMixDatabases` | 通过 |
| 收藏镜像 add/rename/delete/move/import | `TestCacheFavoriteMirrorAddRenameDeleteMoveImport` | 通过 |
| 50 万条旧缓存复制、进度可观测 | `TestCacheMigration500k`（20 个分享 × 25,000 行，13.0s） | 通过 |
| 迁移中断后续跑 | `TestCacheMigrationResumesAfterInterruption` | 通过 |
| 关于页两库大小 | `TestCacheDBSize`、`TestDiagOmitsCacheDBSizeWhenSplitDisabled` | 通过 |
| 清理旧缓存：删行保表、幂等、前置条件 | `TestLegacyCacheCleanupRemovesRowsButKeepsTables`、`TestLegacyCacheCleanupRequiresFinishedMigration`、`TestLegacyCacheCleanupRejectsDisabledSplit` | 通过 |

### 3.2 PR-3 持久目录任务与可续执行器

| 场景 | 用例 | 结果 |
|---|---|---|
| 大目录完整索引，不再有整分享页上限 | `TestCacheExecutorLargeDirectoryCompletesWithoutCap`（2,500 条 / 25 页，`complete=1` 且行数一致） | 通过 |
| 页预算到点让出、下次续跑 | `TestCacheExecutorBudgetYieldsAndResumes` | 通过 |
| 模拟 `kill -9`：租约过期 + 新进程从断点续跑 | `TestCacheExecutorResumeAfterKill`、`TestCacheJobsLeaseRecoveryKeepsCheckpoint`（续跑 token `p3`） | 通过 |
| 100 并发同目录只产生 1 个任务、1 次上游遍历 | `TestCacheSchedulerDedupSingleTraversal` | 通过 |
| 4 用户公平轮转 | `TestCacheFairnessAcrossUsers` | 通过 |
| 单目录失败隔离、保留旧快照 | `TestCacheExecutorFailureIsIsolated`、`TestCacheJobFailureIsIsolatedAndKeepsOldSnapshot` | 通过 |
| `PIKPAK_CACHE_JOBS=off` 不建任务 | `TestCacheJobsOffCreatesNoWork` | 通过 |
| 爬取期间浏览仍响应 | `TestShareCacheBrowseStaysResponsiveWhileCrawling` | 通过 |

后台限流为代码常量（`shareCacheBackgroundRate = 6 req/s`、每账号最多 2 个并发分页、交互请求到达时在页边界让出），由调度器单测覆盖；**真实 `>20k` 条分享的首次索引耗时只能上真机测**，见 5.2。

### 3.3 PR-4 单目录分页

| 场景 | 用例 | 结果 |
|---|---|---|
| 50,000 条目录翻到末页，无重无漏，每页 ≤200 | `TestShareCacheDirPageIterates50K`（store，6.8s）、`TestShareFilesPagesThroughCachedDirectory`（HTTP） | 通过 |
| 翻页途中 generation 变化返回可重试信号 | `TestShareCacheDirPageCursorGeneration` | 通过 |
| 重名文件跨页不丢不重 | `TestShareCacheDirPageDuplicateNamesAcrossPages` | 通过 |
| 无缓存首屏只同步抓前几页 | `TestShareCacheFilesFillsFirstScreenOnly` | 通过 |

### 3.4 PR-5 分层 TTL 与校准

| 场景 | 用例 | 结果 |
|---|---|---|
| 15m / 24h / 3d / 7d 四层阈值精确匹配，冷层无 30 天例外 | `TestCacheTTLLayers` | 通过 |
| 连续 3 次无变化 TTL 翻倍、变化后回落 | `TestCacheTTLAdaptiveDoubling` | 通过 |
| 无变化校准不重写条目、不动 generation/fetched_at | `TestCacheCalibrationKeepsUnchangedDirectory`、`TestShareCacheCheckedAtCalibrationSkipsEntryWrites` | 通过 |
| 一次 tick 把所有到期目录排进审计 | `TestCacheAuditOneTickQueuesEveryDueDir` | 通过 |
| 状态页可见 layer / checked_at | `TestShareCacheStatusShowsLayerAndCheckedAt` | 通过 |

### 3.5 PR-6 搜索 v2

| 场景 | 用例 | 结果 |
|---|---|---|
| 中文 1/2/3+ 字、英文大小写、`&`/`\|`、引号、`%`/`_` 的 golden 用例 | `TestSearchShareCacheGoldenCases` | 通过 |
| 短词有界 LIKE，`total` 为“至少 500” | `TestSearchShareCacheShortQueryBoundsTotal` | 通过 |
| FTS 未就绪/关闭时回退 LIKE，搜索不报错不降级为空 | `TestSearchShareCacheFallsBackWhenFTSUnreadyOrOff` | 通过 |
| FTS 回填可中断续跑 | `TestBackfillShareCacheFTSIsResumable` | 通过 |
| 状态接口不再做三表全量 COUNT | `TestCountShareCacheReadsMaintainedAggregates` | 通过 |

### 3.6 PR-7 陈旧与失败反馈

| 场景 | 用例 | 结果 |
|---|---|---|
| 单目录失败返回旧行 + `error_kind`，其他目录不受影响 | `TestShareCacheDirFailureKeepsSnapshotAndReportsError` | 通过 |
| 退避带 ±20% 抖动并持久化 | `TestShareCacheFailureBackoffJitter`、`TestShareCacheFailureBackoffPersistsOnDirectory` | 通过 |
| 刷新中返回 `refreshing`、旧快照先服务 | `TestShareCacheStaleDirReportsRefreshingWhileTaskRuns`、`TestShareCacheStaleServesAndRequeues` | 通过 |

### 3.7 PR-8 保留、归档与运维

| 场景 | 用例 | 结果 |
|---|---|---|
| v1 导出 → 导入 roundtrip | `TestShareCacheExportImportRoundTrip`、`TestShareCacheExportImportScopedByUID` | 通过 |
| 10k 条归档 gzip 后可重新导入 | `TestArchiveShareCacheRoundTrip10k` | 通过 |
| 冷数据归档/清理与容量上限、收藏不被驱逐 | `TestRunRetentionArchivesColdUnfavoritedAndReimports`、`TestRunRetentionEvictsColdDataLRUAndKeepsFavorites` | 通过 |
| `VACUUM` 后重建 external-content FTS，搜索结果不变、库变小 | `TestCacheMaintenanceVacuumRebuildsFTSAndShrinksDB`、`TestCacheMaintenanceVacuumKeepsSearchResults` | 通过 |

## 4. 50 万条基准对照

命令：`make cache-bench`（500k 条固定数据集、2,006 个目录、最大单目录 50,000 条；2026-12-12 在 16 vCPU 开发容器重跑）。

| 指标 | PR-1 基线 p50 | 2.5.1 p50 / p95 | 说明 |
|---|---:|---:|---|
| `first_full_index`（SQLite 写路径） | 32.9 s | 93.5 s | 现在同时维护 FTS5 trigram 触发器；一次性迁移会暂停触发器交给可续回填 |
| `dir_browse_regular` | 1.71 / 2.26 ms | 1.07 / 1.56 ms | 200 行一页 |
| `dir_browse_50k` | 384.9 / 407.8 ms | 1.06 / 1.60 ms | 改前整目录物化再截断；改后 keyset 取一页，约 365× |
| `search_like_end_to_end`（2 字 CJK） | 221.4 / 256.2 ms | 79.1 / 91.7 ms | 有界 LIKE，不再精确 COUNT |
| `search_fts_end_to_end`（3 字 CJK） | — | 2.51 / 2.70 ms | trigram FTS |
| `count_share_cache_status` | 51.1 / 60.1 ms | 0.034 / 0.051 ms | 读维护好的聚合值，热路径不再三表 COUNT |
| `keyset_page_200` | 1.20 / 1.30 ms | 1.18 / 1.27 ms | 分页 SQL 本身 |
| `replace_dir_upsert_1000` | 45.4 / 67.0 ms | 214.9 / 294.3 ms | 现在每行还维护 FTS 触发器；50 万条全量写入的总成本见 `first_full_index` |

数据集落库后 DB 214,228,992 B（约 204.3 MiB）、WAL 23,591,152 B（约 22.5 MiB）；比 PR-1 的 171.8 MiB 大，主要是 trigram 索引。`defects[]` 里两条 PR-1 复现的现状缺陷（整分享 2000 页上限、状态轮询三表 COUNT）都已标记为由 PR-3 / PR-2 修复。

门槛对照（开发容器）：

- 目录缓存命中 p95 ≤50 ms：1.56 ms ✅
- ≥3 汉字搜索 p95 ≤100 ms：2.70 ms ✅
- 1–2 字搜索 p95 ≤300 ms：91.7 ms ✅
- 状态接口 p95 ≤50 ms：0.051 ms ✅

NAS 的绝对值要在真机上用同一命令校准后再写，见 5.1。

## 5. NAS 真机验收清单（YaoFeng 一次性执行）

安装 `pikpak-2.5.1-x86.fpk` 后按下表逐项确认。除特别说明外，日志看 `/var/apps/top.hypnos.pikpak/var/logs/app.log`，状态看 **设置 → 分享索引缓存**。

### 5.1 升级、默认链路与回退（PR-2 遗留 + 2.5.1）

- [ ] **覆盖升级**：在 2.5.0 上直接安装 2.5.1；绑定、设置、任务记录、收藏都还在。
- [ ] **两库大小**：**设置 → 关于** 显示一行总大小并带“业务库 / 缓存库”明细；`PIKPAK_CACHE_DB=off` 重启后只显示业务库。
- [ ] **迁移进度**：首次启动后缓存库 `pikpak-cache.db` 出现，旧缓存复制在后台进行、进度可见；启动没有被大数据量拖住。
- [ ] **清理旧缓存**：迁移完成后区块显示可释放空间；点“清理旧缓存”执行、完成后提示释放量，刷新后区块消失；重复执行幂等。
- [ ] **缓存库位置与权限**：`${TRIM_PKGVAR}/pikpak-cache.db` 为 0600，WAL/SHM 同目录。
- [ ] **回退**：设置 `PIKPAK_CACHE_DB=off` 重启，浏览/搜索/登录正常（读空旧表、缓存重新爬取，不报 `no such table`）；再改回默认确认缓存库恢复。
- [ ] **基准校准**：NAS 有 Go 工具链时跑 `make cache-bench`，把 `dir_browse_50k`、`search_like_end_to_end`、`search_fts_end_to_end`、`count_share_cache_status` 的 p50 填进 `docs/cache-baseline.md` 第 7 节；没有工具链就在本文件记录该限制。

### 5.2 PR-3 大分享与后台调度

- [ ] **>2000 条分享**：从未缓存的分享进入根目录，首屏先返回；后台继续索引，最终状态为完整（`complete=1`，不再“部分索引”）。
- [ ] **>20k 条分享/目录**：完整索引到末页，条目数与上游一致；记录首次索引耗时。通过标准：整个过程浏览/搜索不卡顿，最终 `next_page_token` 为空。
- [ ] **后台限流**：索引进行中连续操作浏览与搜索，交互请求明显不被后台占满（后台 ≤6 req/s、每账号 2 个分页并发）。
- [ ] **`kill -9` 续跑**：索引中途 `kill -9` 应用，重启后从断点继续；日志里重复抓取不超过约 1 页，失败目录不残留 staging。
- [ ] **100 并发同目录**：脚本并发 100 次打开同一个过期目录，只产生 1 个活动任务、上游只遍历一次。
- [ ] **4 用户公平**：4 个飞牛用户各有到期任务时，5 分钟内每个用户都获得执行。
- [ ] **`PIKPAK_CACHE_JOBS=off`**：设该变量重启，后台任务停止、前台浏览仍可同步取数；改回后任务恢复。
- [ ] **单目录失败**：制造一个目录失败，只该目录显示 `error_kind` 与重试时间，其他目录正常、旧快照仍可读。

### 5.3 PR-4 大目录翻页

- [ ] **>2500 条单目录**：从第一页“加载更多”翻到最后一页，条目无重无漏，每页 ≤200，滚动位置保持。
- [ ] **首屏**：冷目录第一次打开首屏 <2s（NAS 校准；不等待整个目录）。
- [ ] **generation 变化**：翻页途中触发目录刷新，界面提示可重试/自动回到第一页，不混合新旧行。

### 5.4 PR-5 分层 TTL 与审计

- [ ] **四层 TTL**：重进目录 15 分钟内不再打上游；热（7 天内）/温（8–30 天）/冷（>30 天或从未访问）目录的 `next_refresh_at` 在状态里可观察，冷层没有 30 天豁免。
- [ ] **无变化校准**：上游未变时再次校准，条目写入为 0（WAL 几乎不增长），只更新 `checked_at`/`next_refresh_at`/`no_change_count`。
- [ ] **7 天滚动审计**：让应用空跑（或改时钟）观察审计任务把所有目录排入队列；任何目录的 `next_refresh_at` 不超过 7 天。

### 5.5 PR-6 搜索

- [ ] **中文 1/2/3+ 字**：分别搜 1 字、2 字、3 字以上，结果正确；1–2 字最多 500 条并显示“至少共 500 条”。
- [ ] **FTS 回填期间**：强制 `PIKPAK_CACHE_FTS=off`（或回填中）搜索仍可用、自动走 LIKE，不报错、不返回空。
- [ ] **跨收藏搜索**：收藏关系镜像生效，搜索结果与收藏页一致。
- [ ] **状态页性能**：缓存管理页/收藏页 2 秒轮询时不卡（状态接口读聚合值）。

### 5.6 PR-7 陈旧与失败反馈

- [ ] **断网**：断开网络后打开已缓存目录，显示“数据可能不是最新 / 上次更新于…”，旧数据可读；恢复网络后静默刷新一次（最多 60 秒/3 次）。
- [ ] **上游删除**：上游删除文件后刷新，页面提示并更新，不显示已删除文件。
- [ ] **单目录失败提示**：失败目录有明确提示，其他目录不受影响；不会无限轮询。

### 5.7 PR-8 保留、归档与运维

- [ ] **导出/导入**：缓存管理页导出 v1 JSON，清空后重新导入，目录与收藏恢复一致。
- [ ] **清理与容量上限**：删除收藏后对应缓存被清；冷数据按 LRU 驱逐，收藏活跃目录不被驱逐；容量上限生效。
- [ ] **归档**：>90 天未访问的非收藏缓存归档为 gzip 后可重新导入。
- [ ] **维护窗口**：夜间维护后 WAL/DB 大小下降，浏览请求 p95 不退化；搜索仍能命中（VACUUM 后 FTS 已重建）。

## 6. 2.5.1 包

| 项 | 值 |
|---|---|
| 包 | `pikpak-2.5.1-x86.fpk`（6,191,983 B） |
| 本地构建 sha256 | `4f45cec0623dc15c508d07a0c80954d5930476c8511df2444ec7cac767a0e33b` |
| manifest | `version = 2.5.1`、`platform = x86`、`checksum = 5e546c42368662122c519aa862d2e8a0` |
| 二进制 | 解包 `app.tgz` 后 `./pikpak --version` 输出 `2.5.1` |
| 签名 | 本地 `make fpk` 为 unsigned（`fnpack --nosign`）；CI 是否签名取决于仓库 Secrets `FN_DEVELOPER_KEY` / `FN_DEVELOPER_CERT` |

正式包由 tag `v2.5.1` 触发 `.github/workflows/build-fpk.yml` 生成并发布：

- Release：<https://github.com/yaofeng/fnos-pikpak/releases/tag/v2.5.1>
- 下载：<https://github.com/yaofeng/fnos-pikpak/releases/download/v2.5.1/pikpak-2.5.1-x86.fpk>

CI 的 “Verify package carries the version” 步骤会对同一个包断言 manifest `version`、`platform` 和二进制 `--version` 都是 `2.5.1`；升级安装本身按 5.1 第一项确认。

## 7. 已知限制与未覆盖

- **真实上游耗时没有在开发容器测过**：500k 条按每页 100 条至少 5,000 页，首次索引时长取决于真实分享、账号限流和 NAS 磁盘，只能按 5.2 在真机记录。
- **NAS 绝对性能未校准**：本文件所有毫秒数来自 16 vCPU 开发容器，只用于量级与相对比较。
- **FTS 回填在 500k 真实数据上的时长未测**：自动化只用小数据集验证可中断续跑；回填期间回退 LIKE 已覆盖。
- **包签名**：本地构建不带签名；正式包是否签名以 CI release 说明为准，未签名包需要飞牛允许安装第三方应用。
- **旧表仍保留一个发布周期**：2.5.1 不自动删除业务库里的三张旧缓存表，只有用户主动“清理旧缓存”才删除；回退开关保持可用。
