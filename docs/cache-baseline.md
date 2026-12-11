# 缓存 v2 基线（PR-1）

本文件是缓存 v2 的度量基线，来自缓存优化计划的第 1 个 PR：**只增加基准工具、测试与本文档，不改变任何运行时行为**。后续 8 个 PR 的性能验收都以这里的数字为对照——先有数，再谈优化。

- 基线代码：tag `v2.4.11` / commit `be6ab36`（`go.mod` 声明 Go 1.27）。
- 工具入口：`make cache-bench`（内部执行 `go run ./tools/cachebench`）。
- 数据集与测量实现：`internal/cachebench/`；命令行：`tools/cachebench/main.go`。
- 机器与数字只用于量级与方向；**绝对门槛必须在目标 NAS 上校准**，开发容器的数字不能直接当 SLA。

## 1. 环境与机器

| 项 | 值 |
|---|---|
| 机器 | 开发容器，Intel Xeon Processor (Cascadelake)，16 vCPU |
| 内存 | 135,170,465,792 B（约 125.9 GiB） |
| 系统 | linux/amd64 |
| Go | go1.27.5 |
| SQLite（`modernc.org/sqlite` v1.62.0） | 3.54.1 |
| 仓库 | `v2.4.11` / `be6ab36`，`git status` 干净 |

环境配方（与 PPY-5 实测一致；直连 github/proxy.golang.org 会超时）：

```bash
# Go 1.27.5
curl -sSL https://golang.google.cn/dl/go1.27.5.linux-amd64.tar.gz | tar -xz
export PATH=$PWD/go/bin:$PATH
export GOPROXY=https://goproxy.cn,direct
```

## 2. 数据集构成

`internal/cachebench.Generate(500000, 20261211)` 纯算术生成，同一 seed 完全可复现；生成耗时约 0.43–0.51 s（门槛 ≤60 s）。

| 项 | 值 |
|---|---|
| 条目总数 | 500,000 |
| 目录数 | 2,006（root + 大目录 + 4 层链式目录 + 2,000 个平铺目录） |
| 最大单目录 | 50,000 条（`d-big`，按每页 100 条为 500 页） |
| 最大嵌套深度 | 4（root → chain-1 → chain-2 → chain-3 → chain-4） |
| 中文 1 字词 | 124,546 条 |
| 中文 2 字词 | 124,590 条 |
| 中文 3+ 字词 | 248,859 条 |
| 重复文件名 | 每第 7 个文件使用同一个名字（5 个后缀各一个名字，跨目录/同目录重复数千行） |
| 分页异常 token | `tok:d-big:250`（第 250 页后过期）、`tok:d-big:0`（回指首页的循环 token）、`token:malformed:d-big`（畸形 token） |
| 其它 | 文件大小、分类、MIME、修改时间均由序号确定；目录写序固定 |

数据集写成真实 SQLite 缓存后的体积：**DB 171,778,048 B（约 163.8 MiB），WAL 18,132,152 B（约 17.3 MiB）**。数据通过生产写入路径 `Store.ReplaceShareCacheDir` 写入（每目录一个事务、每行一次 UPSERT），与首次全量索引的 SQLite 成本一致。

## 3. 命令

```bash
# 打印基线 JSON（同时写入 dist/cache-bench.json，dist/ 已被 .gitignore 忽略）
make cache-bench

# 只跑 Go benchmark（共享一次 500k fixture；setup 不计时）
go test ./internal/cachebench -run '^$' -bench . -benchtime 1x

# 全量测试
go test ./...
```

`make cache-bench` 输出 JSON 的字段：`machine`、`dataset`、`db_after_seed`、`metrics[]`（每项 `p50_ms`/`p95_ms`/`min_ms`/`max_ms`/`iterations`/`db_bytes`/`wal_bytes`/`mem_peak_rss_bytes`/`heap_alloc_delta_bytes`）、`defects[]`、`notes[]`。单次运行约 63 s（门槛 ≤5 min）。

## 4. 基线结果（500k，第 2 次运行）

| 指标 | 迭代 | p50 | p95 | 说明 |
|---|---:|---:|---:|---|
| `dataset_generate` | 3 | 455.976 ms | 504.831 ms | 内存中生成固定数据集（三次采样） |
| `first_full_index` | 1 | 32,853.225 ms | 32,853.225 ms | 500k 条经 `ReplaceShareCacheDir` 写入（仅 SQLite 写路径，不含上游分页） |
| `dir_browse_regular` | 30 | 1.710 ms | 2.258 ms | ~224 条目录的缓存命中（`GetShareCacheDir`） |
| `dir_browse_50k` | 10 | 384.857 ms | 407.815 ms | 50,000 条目录缓存命中；handler 先物化全部行再按 2,000 截断，单次约 10.5 MB 分配 |
| `search_like_count` | 50 | 149.632 ms | 181.186 ms | 2 字中文搜索的 COUNT 半段（`name_lower LIKE '%流浪%'` + JOIN 收藏） |
| `search_like_fetch_200` | 50 | 76.500 ms | 92.414 ms | 同一搜索的取 200 行半段（store 的 13 个列，`ORDER BY name_lower, file_id LIMIT 201`） |
| `search_like_end_to_end` | 20 | 221.358 ms | 256.169 ms | `Store.SearchShareCache` 全链路（COUNT + local COUNT + 200 行 + 路径展开） |
| `count_all_entries` | 50 | 13.868 ms | 15.600 ms | 全表 `COUNT(*)` |
| `count_dir_entries` | 100 | 6.613 ms | 9.613 ms | 单目录 `COUNT(*)`（5 万行） |
| `count_share_cache_status` | 50 | 51.142 ms | 60.050 ms | 状态接口三表全量 COUNT（`CountShareCache`） |
| `replace_dir_upsert_1000` | 5 | 45.437 ms | 67.022 ms | 1,000 行目录重写：整目录 DELETE + 逐行 UPSERT |
| `keyset_page_200` | 100 | 1.195 ms | 1.299 ms | 计划中的 keyset 分页（`(name_lower, file_id) > cursor LIMIT 200`） |

DB/WAL：除 `replace_dir_upsert_1000` 及之后的指标因写入基准数据使 DB 增至 172,625,920 B 外，其余均为 **DB 171,778,048 B / WAL 18,132,152 B**。进程峰值 RSS 从首次索引后的 238,989,312 B 升至 50k 目录浏览后的 269,201,408 B。

### 可重复性（同机连续两次，p50）

| 指标 | 第 1 次 p50 | 第 2 次 p50 | 偏差 |
|---|---:|---:|---:|
| dataset_generate | 431.409 ms | 455.976 ms | 5.7% |
| first_full_index | 33,212.496 ms | 32,853.225 ms | 1.1% |
| dir_browse_regular | 1.853 ms | 1.710 ms | 7.7% |
| dir_browse_50k | 383.719 ms | 384.857 ms | 0.3% |
| search_like_count | 144.855 ms | 149.632 ms | 3.3% |
| search_like_fetch_200 | 78.666 ms | 76.500 ms | 2.8% |
| search_like_end_to_end | 226.411 ms | 221.358 ms | 2.2% |
| count_all_entries | 13.301 ms | 13.868 ms | 4.3% |
| count_dir_entries | 6.583 ms | 6.613 ms | 0.5% |
| count_share_cache_status | 47.152 ms | 51.142 ms | 8.5% |
| replace_dir_upsert_1000 | 44.177 ms | 45.437 ms | 2.9% |
| keyset_page_200 | 1.199 ms | 1.195 ms | 0.3% |

最大偏差 8.5%，满足「同机连续两次 p50 偏差 ≤20%」。

## 5. 解读

- **50k 单目录浏览不是免费的。** 385 ms 与 ~10.5 MB/次 的分配发生在 handler 的 2,000 行截断之前：`GetShareCacheDir` 先把整目录读进内存，`capShareCacheItems` 才截断，`writeShareDir` 又把 `next_page_token` 固定为空。大目录既慢又无法翻到第 2,001 条。keyset 分页的成本是 1.20 ms，与 385 ms 差两个数量级，是 PR-4 的直接依据。
- **搜索仍然是两次扫描。** 2 字词只能走 `LIKE`：COUNT 150 ms + 取 200 行 77 ms，端到端 221 ms。它们和状态轮询、登录、任务共用 `SetMaxOpenConns(1)` 的同一个连接，所以搜索期间业务请求排队。
- **状态轮询是高频热路径。** `CountShareCache` 的 p50 为 51 ms；爬取进行中，缓存管理页和收藏页每 2 秒轮询一次（`web/src/pages/CacheManager.tsx:64`、`web/src/pages/Favorites.tsx:236`），页面打开时也会各读一次。单次 51 ms 看似不大，但它完整扫描三张表、占住唯一连接；50 万条时这是「浏览/任务偶发卡顿」的稳定来源，而不是理论问题。
- **首次全量索引的 SQLite 成本是 32.8 s**；上游分页另算：500k 条按每页 100 条至少 5,000 页，按每账号 10 req/s 理论上限也要 8.3 分钟以上，且与前台浏览共享同一个限流桶。当前 2,000 页预算连数据量下限都覆盖不了。
- **写放大**：1,000 行目录重写 45 ms，其中整目录 DELETE + 每行一次 Exec；50 万条全量重写时的 WAL 与语句开销会线性放大。这是 PR-3 staging/hash 校准要消除的成本。
- **开发容器 vs NAS**：NAS 的 CPU、磁盘与内存都更弱，绝对毫秒数会明显更大。下表的「绝对门槛」必须在目标 NAS 上跑同一命令后填写，不能拿本文件的数字直接定阈值。

## 6. 复现的两个现状缺陷（后续 PR 的对照）

### 6.1 单分享 2000 页 / 15 分钟硬上限导致大分享永远 partial

- 事实：上游每页固定 100 条（`internal/pikpak/share.go` 的 `ListShareFiles` 设置 `limit=100`），50 万条至少需要 5,000 页；`shareCacheMaxPages=2000`（`internal/httpapi/share_cache_crawler.go:124`）是**整分享**预算，最多覆盖约 20 万条。达到上限时当前目录不落库，也没有页级检查点；置为 truncated 后 24 小时内不再重试，之后从根目录重来，仍然在同一页数截断。
- 对照测试：
  - `TestShareCachePageCapCannotCover500k`（`internal/httpapi/cache_baseline_test.go`）：断言 500k 需要的页数大于当前上限，且上限覆盖的条目数不足 50 万。
  - `TestShareCacheLargeShareIsTruncatedAtPageCap`（同上）：把上限降到 2 页复现同一语义——达到预算时正在遍历的目录整目录丢弃、已抓页不写、无断点；第二次运行仍从该目录第 1 页重抓。
  - 已有测试继续覆盖相邻语义：`TestShareCacheFilesCapsCacheHitAt2000`、`TestShareCacheFilesTruncatesAtThePageCap`、`TestShareCacheCrawlTruncatedDoesNotRequeue`、`TestShareCacheStatusReportsPartialIndex`。
- 这些是**现状对照测试**：PR-3 去掉上限、引入目录级任务与检查点后，应替换/改写为「大分享最终 complete」的测试。

### 6.2 2 秒状态轮询每次都跑三表全量 COUNT

- 事实：`GET /api/share-cache/status` 每次调用 `Store.CountShareCache`，后者对 `share_cache_state`、`share_cache_dirs`、`share_cache_entries` 各做一次 `COUNT(*)`（`internal/store/share_cache.go:809`）。爬取进行中，缓存管理页与收藏页每 2 秒轮询一次；页面打开时也会读取一次。
- 对照测试/基准：
  - `TestCountShareCacheIsFullScan`（`internal/store/cache_baseline_test.go`）：用 `EXPLAIN QUERY PLAN` 证明三条 COUNT 都是按 uid 的索引范围扫描（`SEARCH ... USING [COVERING] INDEX ... (uid=?)`），成本随缓存行数线性增长，不是维护好的计数器。
  - `BenchmarkCountShareCache`（同文件，20k 行）；500k 行数字见上表 `count_share_cache_status`（p50 51 ms）。
  - `make cache-bench` 的 `defects[]` 把该指标与 2 秒轮询写进 JSON。
- PR-3 用 `share_cache_state` 的增量计数替换后，这个测试应改为断言「状态接口不执行全表 COUNT」。

## 7. 在目标 NAS 上校准绝对门槛

有 Go 工具链时（推荐）：

```bash
# 与开发容器相同的命令；NAS 上会慢一些，这是预期的
make cache-bench
```

把输出 JSON 的 `metrics[].p50_ms` 填进下表；随后在本文件中把「绝对门槛」写成 PR-2 ～ PR-9 的可测阈值（例如「p95 ≤ 基线 × 1.2」）。

| 指标 | 开发容器 p50 | 目标 NAS p50 | 绝对门槛（待 NAS 校准） |
|---|---:|---:|---|
| `dir_browse_50k` | 384.857 ms | 待填 | 待定 |
| `search_like_end_to_end` | 221.358 ms | 待填 | 待定 |
| `count_share_cache_status` | 51.142 ms | 待填 | 待定 |
| `replace_dir_upsert_1000` | 45.437 ms | 待填 | 待定 |
| `keyset_page_200` | 1.195 ms | 待填 | 待定 |

若 NAS 上无法安装 Go 1.27.5：记录该限制即可，不阻塞本 PR；后续 PR 的验收使用「相对基线倍数」在 NAS 上以相同方式测量，禁止把开发容器的绝对毫秒写成门槛。

## 8. 回滚

本 PR 对运行时零影响。回滚只需删除：

- `internal/cachebench/`（`dataset.go`、`bench.go`、`bench_test.go`）
- `tools/cachebench/`
- `internal/httpapi/cache_baseline_test.go`
- `internal/store/cache_baseline_test.go`
- `docs/cache-baseline.md`
- `Makefile` 的 `cache-bench` target 与 `.PHONY` 中的条目

新增代码不引入新的生产依赖，`go.mod` / `go.sum` 不变。
## 9. PR-4 更新：单目录 keyset 分页（2026-12-11）

PR-4 把 `GET /api/share/files` 从「整目录读入内存再截断」改为 keyset 分页：游标 `(name_lower, file_id)` + 目录 `generation`/`fetched_at`，每次最多 200 行，`total` 直接读目录行 `item_count`。`dir_browse_*` 指标的含义随之变化：现在测的是**一次 200 行页读取**（`GetShareCacheDirPage`），不再是整目录物化；与 PR-1 的绝对值不是同一种工作量，列在一起只说明量级变化。`dir_browse_50k` 使用目录中点处的生产游标（即「加载更多」实际发送的 token），不是只测第一页；SQL 用 row-value 比较 `(name_lower, file_id) > (?, ?)`，查询计划走 `idx_cache_entries_parent` 的范围 seek。

| 指标 | PR-1 p50 / p95 | PR-4 p50 / p95 | 说明 |
|---|---:|---:|---|
| `dir_browse_regular` | 1.710 / 2.258 ms | 0.974 / 1.465 ms | ~224 条目录的一页（limit 200） |
| `dir_browse_50k` | 384.857 / 407.815 ms | 0.998 / 1.405 ms | 50k 目录中点的一页；heap Δ ≈ 2.4 MB（改前约 10.5 MB/次） |

- 命令：`make cache-bench`（500k 数据集，16 vCPU 开发容器，约 56 s，2026-12-11 复测）。
- 「50k 条单目录翻到最后一页、条目无重无漏、每响应 ≤200」由 `TestShareCacheDirPageIterates50K`（store）与 `TestShareFilesPagesThroughCachedDirectory`（HTTP）覆盖；50 万条全量翻阅不在单测里，由 PPY-11 在 NAS 上统一验收。
- 开发容器 p95 1.41 ms，远低于计划的 50 ms 门槛；NAS 绝对数仍需在 PPY-11 校准，不能把本表当 SLA。

## 10. PR-6 更新：搜索 v2（2026-12-12）

PR-6 新增 FTS5 trigram 索引 `share_cache_fts`（external content，`content_rowid='rowid'`），`SearchShareCache` 按词长分流：所有词 ≥3 Unicode 字符走 `MATCH`，任一短词走有界 LIKE。两条路径都把 `total` 限制在 500 条匹配以内：达到上限时 `total` 是下界，API 返回 `total_at_least=true`，前端显示“至少共 500 条”。FTS 结果按索引顺序取一页（≤ limit+1），只在返回前对页内排序；对 50 万条数据集上几万条命中的词，全量按名排序要读取数万内容行（实测 100 ms+），而界面只展示一页。

| 指标 | PR-1 p50 / p95 | PR-6 p50 / p95 | 说明 |
|---|---:|---:|---|
| `search_like_end_to_end` | 221.358 / 256.169 ms | 81.214 / 87.872 ms | 2 字 CJK，有界 LIKE（LIMIT 501，不执行 COUNT） |
| `search_fts_end_to_end` | — | 2.616 / 3.123 ms | 3 字 CJK，FTS 有界 COUNT + 200 行 + 页内排序 |
| `count_share_cache_status` | 0.046 / 0.073 ms | 0.050 / 0.079 ms | 状态接口仍读维护聚合，另加 5 个 `cache_meta` 主键读 |

- 命令：`make cache-bench`（500k 数据集，16 vCPU 开发容器，2026-12-12）。
- `first_full_index` 从 PR-1 的约 63 s 增至 92 s：500k 行的首次索引现在同时维护 trigram 触发器；一次性旧缓存迁移会暂停触发器，把索引交给可续回填。
- 门槛（计划）：≥3 汉字 p95 ≤100 ms；1–2 字 p95 ≤300 ms 且最多 500 条；状态接口 p95 ≤50 ms。开发容器均达标；NAS 绝对数由 PPY-11 校准。
