# 完整备份（加密）与通知分级 设计（2.2.0）

日期：2026-12-04　|　状态：待批准　|　目标版本：2.2.0

## 意图

两件事，一个版本：

1. **完整备份**：现有备份导出不含登录信息与密钥（后端刻意排除 token）。新增可选的「完整备份」：导出本 fnOS 用户的 PikPak 账号与 token、以及（仅管理员）全局搜索密钥，**整份文档用口令加密**；导入时自动解密并**合并**——账号只补不覆盖，本机已有会话绝不被导入冲掉。
2. **通知分级与消息中心归位**：浮窗按 INFO / WARN / ERROR 三级用边框颜色区分，ERROR 不自动消失（需手动关闭）；关闭按钮由「关闭」二字改为 × 图标；消息中心铃铛从右上角移入左侧边栏底部，与「设置」同一行、靠右对齐，面板向上展开。

版本号：Makefile `VERSION` 与 `manifest` 同步 2.2.0。交付后按惯例把构建产物复制到 remote/fn-private。

## 现状（改造面清单）

- `internal/httpapi/routes_backup.go`：`GET /api/backup` 生成 format 1 明文文档（设置 + 分享收藏 + 电影收藏 + 分组），注释明确「不携带 OAuth 会话」；`POST /api/restore` 校验 format 1、版本不高于本机后合并（收藏 `InsertIfAbsent`，设置覆盖）；全局`search_api_key` 若被手工写入文件，恢复时因 `isGlobalSettingKey` 而被接受写入（现存注释如此说明）。
- `internal/store/store.go:217` `PutCredential`：按 `account_id` 加密落库（`credentials2`，PK 全局唯一）；`internal/store/accounts.go`：`pikpak_accounts`（`id` 全局 PK、`uid`、`pikpak_sub`）、`AccountIDBySub` 按 sub 查重、`PutAccount`/`GetAccount`/`GetAccountCredential`。
- `internal/fnos/identity.go`：`Identity{UID, Username, IsAdmin}`，`X-Trim-Isadmin` 头。
- `web/src/api.ts`：`apiDownload` 仅 GET；`apiUploadJSON` 原样 POST 文件文本；协议错误自动 `notifyError`，`ApiError` 携带 code。
- `web/src/toast.ts`：`ToastKind = 'error' | 'ok'`；活动浮窗 5 条上限、按 message 去重；历史 200 条、message+kind 去重（count/seen）。
- `web/src/components/Toaster.tsx`：全部浮窗 5000ms 自动关闭；关闭按钮是文字链接「关闭」。
- `web/src/components/MessageCenter.tsx`：`.msg-root` 固定右上角（z-index 70），面板向下展开；`App.tsx` 挂在 `<Toaster/>` 旁。
- `App.tsx:337-383` `.sidebar-foot`：传输进度、配额、`/settings` 导航、调试入口纵向排列；`.sidebar` 无 `overflow: hidden`。
- `web/src/pages/Settings.tsx:181-223`：备份卡片，导出/选择文件/直接恢复，无口令、无「完整」选项。
- 后台静默刷新失败：`Files.tsx:180`（refreshQuiet）经普通 `apiGet` 由 api.ts 自动报 ERROR；`ShareBrowser.tsx` revalidate 除 `pass_code_wrong` 外**静默吞掉**（代码注释：用户未要求的检查报错是噪音）。

## 方案与取舍

### 完整备份

- **A（选定）：服务端加密**。新增 `POST /api/backup/full`，请求体带口令；Go 1.27 标准库 `crypto/pbkdf2` + `crypto/aes`+`cipher`（AES-256-GCM）把**整份文档**加密成信封 JSON 响应。导入：口令随信封 POST 到 `/api/restore`，服务端解密后合并。token 永不明文离开服务端；口令经过服务端，但服务端本就持有 token，它就是信任边界。零新依赖。
- B 浏览器加密（Web Crypto）：口令不出浏览器，但服务端必须先把含明文 token 的文档发给浏览器，明文多走一趟网络，且无法测试于 Go 侧；弃。
- 只加密密钥段：文件其余部分（收藏标题、分享 ID）仍可读，且加密实现更碎；用户已定「整个文档加密」，弃。

### 通知分级

- **A（选定）：`ToastKind` 扩为 `'info' | 'warn' | 'error'`**，`ok` 全量改名 `info`；边框颜色分级；仅 info/warn 自动关闭，error 常驻。铃铛移入侧边栏。
- B 另建等级字段与 kind 并存：两套状态同步无收益，弃。

## 详细行为

### ① 完整备份导出

- 端点：`POST /api/backup/full`，请求体 `{"passphrase": "..."}`（JSON；沿用 `requireJSONBody` + 小上限）。口令长度 8–200，非法返回 400 `backup_passphrase_short`（「口令至少 8 位」）。
- 内容（内层文档，明文只在服务端内存中出现）：
  - 现有 format 1 的全部字段（settings / share_favorites / video_favorites / video_groups）；
  - `accounts`：调用者名下**同时存在凭据行（`credentials2`）**的每个 `pikpak_accounts` 行 + 其凭据：
    `{pikpak_sub, display_name, avatar, vip_type, vip_expire, status, bound_at,
      auth_type, client_id, access_token, refresh_token, device_id,
      access_expires_at, refresh_expires_at, scopes}`。
    只有状态占位、没有凭据的行（`SetAccountStatus` 的兜底 INSERT 会造出这种行，`id` 甚至为空）**不导出**——它们不是登录信息，导入它们会在目标机伪造「已绑定但无 token」的幽灵账号（`HasAnyCredential` 变真、刷新机制反复打空凭据）；目标机首次使用时凭会话失败自会重建 `reauth_required` 状态。
  - `settings.search_api_key`：**仅当调用者 `Identity.IsAdmin`** 时包含（全局密钥属于整台机器）。主密钥（`loadOrCreateKey` 的 key 文件）**永不导出**。
- 加密：PBKDF2-HMAC-SHA256（`iterations: 600000`，16 字节随机 salt）派生 32 字节密钥，AES-256-GCM（12 字节随机 nonce）。响应信封：
  ```json
  {"format": 2, "encrypted": true, "kdf": "pbkdf2-sha256", "iterations": 600000,
   "salt": "<b64>", "nonce": "<b64>", "ciphertext": "<b64>"}
  ```
  `ciphertext` 是内层文档 JSON 的密文（GCM tag 含于 ciphertext 尾部）。内层 `format: 2`，`app_version` 为当前版本。
- 响应：`Content-Type: application/json`、`Content-Disposition: attachment; filename="pikpak-backup-full-YYYYMMDD.json"`（沿用现有日期格式）。
- 导出失败（读库等）沿用 500 `internal`。

### ② 导入：解密与合并

- `/api/restore` 请求体可为两种：
  - **format 1 明文**（现状，不变）；
  - **format 2 信封 + 口令**：浏览器读入文件后若 `encrypted === true`，把 `passphrase` 字段附加到该 JSON 对象再 POST。
- 服务端先解码为超集结构：`encrypted: true` 时校验 `format`（>2 或未知 `kdf` → 400 `bad_backup_format`）、解密（口令错 → 400 `backup_passphrase_wrong`「备份口令不正确」）、解析内层文档（内层 format 必须为 2）、对内层 `app_version` 做现有 `versionNewer` 检查（更新版本 → 400 `backup_version_too_new`）。
- 合并语义（与现状一致的部分照旧）：
  - **设置**：`settingSpecs` 内键覆盖。例外：`search_api_key` 仅在**调用者为管理员且本机该键为空**时写入（两种请求体都适用；非管理员导入管理员文件时该段静默跳过）。
  - **分享收藏 / 电影收藏**：`InsertIfAbsent`，只补不覆盖。
  - **分组**：与现有统计一致。
  - **账号（新增）**：逐条判断本机是否已有该账号——匹配键首选 `pikpak_sub`（非空时）；`pikpak_sub` 为空时回退 `client_id + device_id`（device_id 在 `credentials2` 密文里，需 `GetAccountCredential` 解密本机有凭据的账号逐条比对）。已有 → `skipped`，**绝不动本机凭据**；没有（含无任何匹配键可用）→ 生成本机新 account id（`store.NewAccountID`，导出 id 属源机器、且 `pikpak_accounts.id` 全局唯一，不复用），`PutAccount`（status 为 `active|reauth_required|disabled` 之一则沿用，否则 `active`；`bound_at` 沿用导出）＋ `PutCredential`（store 用本机主密钥重新加密）。**账号行与凭据永远成对写入**。可匹配账号的重复导入幂等；无 `pikpak_sub` 的账号在同一文件重复导入时，其新增凭据的 `client_id+device_id` 在第二次即命中回退键，同样幂等。
  - 前端在恢复成功后派发 `pikpak:account-changed`（既有事件），让外壳与设置页立即刷新账号列表。
- 结果结构扩展：`restoreResult` 增加 `accounts: {added, skipped}`；前端摘要行同步新增。

### ③ 设置页 UI（完整备份）

- 备份卡片新增复选框「包含登录信息与密钥（完整备份）」（默认不勾选；仅当勾选时显示两个口令输入框：口令 + 确认口令，`type=password`）。前端校验：至少 8 位、两次一致，不满足 `notify(..., 'warn')` 并中止。
- 勾选后「导出备份」按钮改打 `POST /api/backup/full`（`apiDownload` 增加 POST 变体），其余下载逻辑不变（blob + a[download]）。
- 导入：选中文件后读文本并 `JSON.parse`（解析失败照旧交给服务端报 `bad_json`）；若 `encrypted === true` → 卡片内出现「输入备份口令」行（口令输入 + 确定/取消，文件暂存），确定后把口令附加进文件 JSON 再提交；明文文件照旧直接 POST。
- 成功后调用既有 `load()` 刷新表单，摘要改用 `restoreSummary` 新格式（增加账号行）。

### ④ 通知分级（toast.ts / Toaster / MessageCenter）

- `ToastKind = 'info' | 'warn' | 'error'`；`notify(message, kind = 'error', detail?)` 签名不变，`'ok'` 全部调用点机械改名 `'info'`；`Message` 同。
- 自动关闭：仅 info、warn 有 5000ms 计时；**error 常驻**，只能手动关闭。活动浮窗上限 5 条不变（超出时最旧的被挤出，不论等级）。
- 视觉：`.toast.info` 边框 `var(--border)`（现状 ok 样式）；`.toast.warn` 边框新增 CSS 变量 `--warn`（亮色 `#b45309`、暗色 `#fbbf24`）；`.toast.error` 边框 `var(--error)`（现状）。`toast-message` 默认色随等级：info `var(--fg)`、warn `var(--warn)`、error `var(--error)`；详情展开按钮保留文字「详情/收起」。
- **关闭按钮改图标**：`Toaster` 的「关闭」文字链接换成 `CloseIcon size={14}` 图标按钮（`icon-btn`，`aria-label`/`title` = `t('common.close')`）。`MessageCenter` 单条删除已是图标，不变。
- 历史面板圆点：`.msg-dot.info`（`--border`）、`.msg-dot.warn`（`--warn`）、`.msg-dot.error`（`--error`）；带 `detail` 的条目可展开详情（不再仅限 error）。
- WARN 来源（本期只一处，均为「后台静默刷新失败、页面仍显示缓存」）：
  - `Files.tsx` refreshQuiet 的 catch（stale 缓存命中后的后台刷新）。现状它用普通 `apiGet`，ApiError 由 api.ts 自动报 ERROR；改为 `apiGetQuiet`，页面 catch 对**任何**错误统一 `notify(通用文案, 'warn', detail)`——通用文案新增 i18n 键「后台刷新失败，仍显示缓存内容」，detail 放原始错误（ApiError.detail 或 message）。前台 `fetchPage` 失败保持 ERROR。
  - `ShareBrowser.tsx` revalidate：**保持现状的静默**（仅 `pass_code_wrong` 继续以 ERROR 报出并弹表单）。其代码注释明确「用户没要求的检查若报错是噪音」，且失败后进子目录会走既有 `share_session_missing` 恢复路径，加 WARN 是新增噪音而非降级——这是对先前「两处」说法的修正。
  其余失败保持 ERROR。

### ⑤ 消息中心铃铛移入侧边栏

- `MessageCenter` 从 App 顶层 `<Toaster/>` 旁移入 `.sidebar-foot`：与「设置」包进同一行容器（`.sidebar-settings-row`，`display:flex; align-items:center`），设置导航 `flex:1`，铃铛是右侧 24×24 `icon-btn`（含未读角标）。
- `.msg-root` 不再 `position: fixed`，改为行内相对定位；`.msg-panel` 由「向下」改为**向上**展开：`bottom: calc(100% + 6px); right: 0; top: auto`，宽度 `min(380px, …)` 不变，z-index 70 保持（覆盖浮窗层）。面板向左越过侧边栏边界属于预期（`.sidebar` 无 overflow 裁剪）。
- 未读数、单删、清空、点外关闭、排序逻辑不变。

## 非目标

- 不导出：加密主密钥、下载目录授权（machine-local）、fnOS 用户表、`listCache`/`dirCache` 等本机缓存。
- 不做账号「覆盖式」导入、不做导出范围勾选（不选「包含哪些账号」——全量本用户账号）。
- 不改明文备份的既有行为（除 search_api_key 的管理员+空值新规则）。
- 不做浮窗动作按钮、分级过滤、消息持久化。
- 移动端专项不做（沿用桌面优先）。

## 测试与验证

- Go（`internal/httpapi/routes_backup_test.go` + `internal/store` 视需要）：
  - 加密往返：导出→解密还原字段齐全（含 token 明文一致）；
  - 口令过短/缺失/错误分别返回指定 code；密文篡改（GCM 校验失败）返回 `backup_passphrase_wrong` 或 `bad_backup_format`（按实现归一处，测试钉住行为）；
  - format 1 明文导入回归不变；
  - 账号合并：同 sub 跳过且本机凭据不变、新 sub 新增并可用 `GetAccountCredential` 读到 token、重复导入不产生重复行（含无 sub 时经 `client_id+device_id` 回退匹配）；无凭据的状态占位行不从导出中出现、也不会随导入生成；
  - 管理员判定：非管理员导出不含 `search_api_key`、导入时该段跳过；管理员导入仅在本地为空时写入；
  - 信封 format > 2 / 未知 kdf → `bad_backup_format`；内层 app_version 更新 → `backup_version_too_new`。
- 前端 vitest（node 环境）：`backup.ts` 的完整备份文件名与带账号行的 `restoreSummary`；加密文件识别纯函数（如 `isEncryptedBackup`）。
- `npm test`、`npm run lint`、`npx tsc -b`、`go test ./...` 全绿。
- `docs/smoke-checklist-multi-account.md` 增补：完整备份导出→异地导入免重新绑定、错口令被拒、合并不重复、非管理员无密钥；浮窗三级配色、ERROR 常驻、关闭图标、铃铛位置与面板向上展开。

## 留给 builder 的

- PBKDF2 迭代数/盐/nonce 的具体常量名与信封字段的 Go 结构体布局（值已定：600000 / 16B / 12B / AES-256-GCM）。
- 口令错与密文损坏的 code 归并方式（实现可选统一为 `backup_passphrase_wrong`，测试按实际钉住）。
- Settings 卡片内口令区的具体布局（行内输入 vs 分组）与按钮文案。
- 侧边栏行容器的 CSS 细节（间距、铃铛大小）与暗色下 `--warn` 的具体取值微调。
- `apiDownload` POST 变体的命名与错误处理复用方式。
