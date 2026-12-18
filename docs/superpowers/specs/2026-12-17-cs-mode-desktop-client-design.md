# CS 模式（桌面客户端）设计

**日期：** 2026-12-17
**状态：** 需求已对齐，待实现
**对应需求：** PPY-38 增加 CS 模式：同功能桌面客户端方案选型与 GitHub workflow 打包

## 1. 已确认决策

YaoFeng 在需求对齐中确认了以下关键决策，其余项按第二轮分析表中的推荐默认值执行。

| # | 决策项 | 结论 |
|---|---|---|
| 1 | 客户端技术 | **Wails v3**（Go + 系统 WebView，无 Rust） |
| 2 | 客户端形态 | **本地 UI + API**：React 前端打包进客户端，连接独立服务端 |
| 3 | 服务端入口 | **独立 HTTP 入口**（独立 TCP 端口，仅 token 鉴权）。TLS 由用户后续自行用反向代理解决，开发按 HTTP 进行 |
| 4 | Token 范围 | 不限制权限，与飞牛网页内使用应用同功能（**token 配置功能除外**）。每设备一枚，绑定飞牛用户，覆盖该用户当前及以后新增的所有 PikPak 账号，继承目录 ACL |
| 5 | Token 管理 | 仅在飞牛网页登录后的「设置」中签发/查看/重新生成/撤销；桌面 token 不能调用管理接口 |
| 6 | Token 保管 | **方案 A：本地 Go 反向代理持有 token**。WebView 不接触长期 token，本地代理统一加 `Authorization: Bearer` |
| 7 | Token 生命周期 | 90 天到期、手动换发/重新生成；明文仅展示一次；服务端只存 SHA-256 摘要；客户端存 OS 凭据库并绑定服务端地址；到期前 14 天提醒 |
| 8 | 撤销语义 | 撤销立即拒绝新请求与后续视频分段；已提交到 NAS 的下载任务继续执行 |
| 9 | 视频 Range | stream token 绑定桌面 token ID；桌面端 stream token TTL 1 小时（Web 保持 6 小时）；每次 Range 请求校验撤销/过期与绑定关系 |
| 10 | 版本协商 | `/api/health`（及 `/api/desktop-token/self`）返回 `api_version`、`min_client_version`、`capabilities`；客户端带 `X-Client-Version`；不兼容时阻止业务并提示升级哪一端 |
| 11 | 平台 | macOS 13+（universal：arm64 + x64；Go 1.27 工具链最低支持 macOS 13.0）与 Windows 10+（x64）；不做 Linux 桌面端、不做移动端 |
| 12 | 客户端功能边界 | 不操作客户端本机：隐藏播放器本机「下载」链接、图片本机下载、备份导出/导入、缓存导出/导入；上传与下载目录改用服务端路径（`/api/fs/folders` + `/api/fs/list`）浏览器选择；下载仍走现有服务端队列写入飞牛目录 |
| 13 | 签名 | 不需要签名证书；桌面产物为未签名测试包（macOS 仅为 arm64 可运行做 ad-hoc 签名），发布说明明确告知 |
| 14 | 应用标识 | Bundle ID `top.hypnos.pikpak`，应用名 `PikPak` |
| 15 | 更新 | 手动「检查更新」+ 用户确认；Ed25519 签名 manifest（`latest.json` + `latest.json.sig`）；更新源地址与公钥通过构建注入，未配置时界面明确提示；下载由用户在浏览器完成（v1 不做应用内自替换安装） |
| 16 | 用户状态 | token 请求时校验飞牛用户是否仍被 fnOS 接受（官方 Open API 无用户状态能力，使用文档化的 `trim.file.getUserAccessibleFolders` 探测；仅合法 `paths` 数组含空数组合法才视为 active，缺失/异常响应按查询失败处理；取消或超时请求不写入 5 分钟缓存，下一请求立即重试），fail closed：明确停用返回 403 `user_inactive`，状态查询失败返回 503 `user_status_unavailable`。官方 API 无可靠停用判据，真实停用行为待真机确认；fnOS 侧封装在 `internal/fnos/userstatus.go`，获得明确停用信号只改该适配文件 |
| 17 | 单 profile | v1 单 active profile，切换服务器需重新输入 token；记录 token 创建/撤销/最后使用（时间、IP、UA），token 不进日志 |
| 18 | 发布 | GitHub Releases；`build-fpk.yml` 保持现状；新增 `build-desktop.yml` 打包桌面端、生成 `SHA256SUMS`/SBOM/签名 manifest，上传 Release 资产 |

## 2. 架构总览

```
飞牛 Web UI（原有，不变）
  Browser → fnOS 网关 → Unix socket app.sock → httpapi.NewMux
      身份：X-Trim-Userid（仅网关通道）
      /app/pikpak/* 页面 + /api/* 全部业务路由 + /api/desktop-tokens* 管理路由 + Web stream 路由

桌面客户端（macOS / Windows，Wails v3）
  WebView ──http://127.0.0.1:<随机端口>/p/<随机前缀>/──▶ 本地 Go 服务器
      静态资源（内嵌 React 构建产物）+ __client/* 本机端点
      /p/<前缀>/api/*  ──加 Bearer + X-Client-Version──▶ 服务端 CS 入口
      （本地代理持有长期 token；WebView 只在首次配置表单输入一次）

飞牛 NAS 服务端
  独立 HTTP 监听（默认 :8788，--cs-listen / PIKPAK_CS_LISTEN）
      token 鉴权中间件 → Token 校验 → 用户状态检查（5 分钟缓存）→ 注入 Identity
      → 业务路由（复用 registerCommonRoutes）+ /api/desktop-token/self + CS stream 路由
      CS 入口不注册 token 管理路由；不读 X-Trim-Userid，不回退 dev UID；不设 CORS
```

关键点：

- 前端 `web/src/api.ts` 的 `basePath` 从 `window.location.pathname` 推导。本地服务器把页面挂在 `http://127.0.0.1:<port>/p/<random>/` 下，`basePath` 自动等于 `/p/<random>`，所有 API、stream、缩略图、头像与 `__client/*` 请求无需注入 API base 即可走本地代理。
- 服务端两个入口共享业务路由：把现有 `NewMux` 中的路由注册抽成 `registerCommonRoutes`；网关入口追加 token 管理、gateway 路由、SPA 与网关身份中间件；CS 入口追加 `desktop-token/self`、CS stream 路由与 token 鉴权中间件。
- 所有现有 handler 通过 `fnos.IdentityFrom(r.Context())` 取身份；CS 中间件把 token 绑定的 `fnos.Identity` 注入同一 context key，因此文件、传输、任务、播放、分享、设置等 handler 无需逐个改造。
- 现有 Web 的 `<video>`/`<img>` 无法带自定义头，所以 Web stream 路由仍由签名 token 鉴权、在网关身份中间件之外；桌面端所有请求（包括 `<video>` Range）都经过本地代理，代理统一加 Bearer，CS 入口要求 Bearer + 绑定桌面 token 的 stream token 双重校验。

## 3. 服务端设计

### 3.1 共享契约 `cscontract`

根模块新增 `cscontract` 包（仅标准库），服务端与桌面模块（通过 `replace fnos-pikpak => ..`）共同引用：

- `APIVersion = 1`、`MinClientVersion = "2.8.0"`、`HeaderClientVersion = "X-Client-Version"`
- `TokenPrefix = "pkdt_"`、`TokenTTL = 90 天`、`ExpiryWarnDays = 14`
- `WebPlayTokenTTL = 6h`、`DesktopPlayTokenTTL = 1h`
- `ServiceName = "top.hypnos.pikpak"`
- 错误码常量：`token_required`、`invalid_token`、`token_expired`、`token_revoked`、`scope_forbidden`、`user_inactive`、`user_status_unavailable`、`client_version_required`、`client_too_old`、`server_too_old`、`incompatible_version`、`not_connected`、`server_unreachable`、`invalid_url`、`upstream_error`、`bad_name`
- `CompareVersions(a, b) (int, bool)` 与 `VersionAtLeast(current, minimum) bool`：解析 `v` 前缀与 `-build` 后缀、2~3 段数字版本；非法版本返回 false。

### 3.2 Token 数据模型与存储

迁移追加在 `internal/store/migrate.go` 末尾：

```sql
CREATE TABLE desktop_tokens (
  id             TEXT PRIMARY KEY,          -- 16 hex 公开 id
  uid            INTEGER NOT NULL,          -- 绑定的飞牛用户
  name           TEXT NOT NULL,             -- 设备名（1~64 字符）
  token_hash     TEXT NOT NULL UNIQUE,      -- SHA-256(明文 token) 的 hex
  scope          TEXT NOT NULL DEFAULT 'full', -- full | readonly（预留）
  created_at     TEXT NOT NULL,
  expires_at     TEXT NOT NULL,
  last_used_at   TEXT NOT NULL DEFAULT '',
  last_used_ip   TEXT NOT NULL DEFAULT '',
  last_used_ua   TEXT NOT NULL DEFAULT '',
  revoked_at     TEXT NOT NULL DEFAULT '',
  revoked_reason TEXT NOT NULL DEFAULT ''
);
CREATE INDEX idx_desktop_tokens_uid ON desktop_tokens(uid, created_at);
```

- 明文格式：`pkdt_<id>_<base64url(32 字节随机数)>`（无 padding），只在创建/重新生成响应中出现一次；永不落库、永不写日志。
- Store 方法：`CreateDesktopToken`、`ListDesktopTokens`（未撤销，按创建时间倒序）、`GetDesktopToken`（按 uid+id，归属隔离）、`FindDesktopTokenByHash`（包含已撤销/已过期行，用于区分错误码）、`TouchDesktopToken`、`RevokeDesktopToken`、`RotateDesktopToken`（事务：旧 token 置 `revoked_reason='rotated'`，同 uid/name/scope 新建）。
- 最后使用时间节流：鉴权中间件每次请求读库校验（撤销立即生效），仅当 `last_used_at` 为空或距今 ≥ 1 分钟时写回一次。
- 审计日志字段：`event=created|rotated|revoked`、`uid`、`token_id`、`name`；不记录 token 明文或摘要。

### 3.3 Token 管理接口（仅网关宿主）

仅在 `NewMux` 注册；CS 入口未注册这些路由：

| 方法与路径 | 说明 |
|---|---|
| `GET /api/desktop-tokens` | 列出当前飞牛用户未撤销的 token：`id,name,scope,created_at,expires_at,last_used_at,last_used_ip,last_used_ua` |
| `POST /api/desktop-tokens` | 创建：`{"name":"..."}` → 返回同字段 + `token`（明文一次）；有效期 90 天 |
| `POST /api/desktop-tokens/{id}/rotate` | 重新生成：撤销旧 token、新建同名 token，返回新明文一次；旧 token 的下次请求立即 401 |
| `DELETE /api/desktop-tokens/{id}` | 撤销：`{"ok":true}`；仅本人 token，否则 404 |
| `GET /api/desktop-token/self` | 仅 CS 入口、token 鉴权：返回当前 token 元数据与 `api_version/min_client_version/server_version/capabilities`，不含明文与摘要 |

状态变更接口保持 `requireJSONBody` 的 CSRF 约束；错误统一 `{"error":{"code":"...","message":"..."}}`。

### 3.4 CS 独立入口与鉴权中间件

- `cmd/pikpak/main.go`：`--cs-listen` 标志；环境变量 `PIKPAK_CS_LISTEN`；在 fnOS socket 模式（未传 `--listen`）默认 `:8788`；`off` / 空值禁用；开发模式（`--listen`）默认不启用，除非显式设置。CS 监听失败只记录错误日志、不阻断网关入口（fail-soft）。
- HTTP Server：`ReadHeaderTimeout: 10s`、`IdleTimeout: 120s`、不设 `WriteTimeout`（视频流式）。
- `withDesktopToken(deps, next)` 顺序：
  1. 解析 `Authorization: Bearer <token>`（仅请求头，拒绝查询参数）；缺失/格式错 → 401 `token_required`。
  2. `SHA-256(token)` 查库；未找到 → 401 `invalid_token`；已撤销 → 401 `token_revoked`；已过期 → 401 `token_expired`；scope 非 `full` → 403 `scope_forbidden`。
  3. 客户端版本检查：读 `X-Client-Version`；缺失 → 426 `client_version_required`；低于 `MinClientVersion` → 426 `client_too_old`（正文附 `min_client_version/api_version/server_version`）。
  4. 用户状态：`UserStatusChecker.Active(ctx, uid)`；返回 false → 403 `user_inactive`；返回错误（含 fnOS 不可达/权限或接口异常）→ 503 `user_status_unavailable`，两者均 fail closed。
  5. 注入 `fnos.WithIdentityContext(ctx, Identity{UID: uid})` 与桌面鉴权上下文 `{TokenID, UID, Scope}`；按节流更新 last_used（IP 取 `RemoteAddr`，默认不信任 `X-Forwarded-For`；UA 截断至 200 字符）。
  6. 请求日志使用既有 `withRequestLog`，只记录 method/route/status/uid/duration。
- CS 入口忽略 `X-Trim-Userid`，不注册 `/api/gateway/*`、SPA、token 管理路由；不输出任何 CORS 头。
- 用户状态检查：fnOS Open API 不提供用户状态能力或 `trim.user.*` scope（调用 `trim.user.getUserInfo` 会返回 403 Forbidden/200003），`internal/fnos/userstatus.go` 使用文档化的 `trim.file.getUserAccessibleFolders`（scope `trim.file.userAccess`）探测 uid 是否仍被 fnOS 接受：只接受包含 `paths` 数组的合法成功响应（空数组表示用户没有授权目录，同样视为 active）；缺失 `data`、`null`、`{}`、缺 `paths` 或类型错误均视为查询失败（fail closed），避免异常响应被误判为活跃。`httpapi.NewCachedUserStatus(fetch, 5*time.Minute, time.Now)` 缓存成功与网关失败结果，但请求上下文取消/超时产生的错误不写入缓存，下一请求立即重试。`FnOSUserStatus(nil)`（开发模式无 fnOS）返回 active。官方文档没有可靠的停用判据（目录查询成功且空列表与停用无法区分），真实停用用户行为需真机确认；若获得明确停用信号仅修改该适配文件。

### 3.5 版本协商

- `/api/health`（两个入口）新增：`api_version: 1`、`min_client_version: "2.8.0"`、`capabilities: {desktop_tokens: true, desktop_stream: true}`，保留 `ok/version/uid`。
- 服务端对过旧客户端返回 426（见 3.4）；客户端在连接探测与响应处理中判断：服务端无 `api_version` 或 404 → `server_too_old`；服务端 `api_version > 客户端支持值` 或 `min_client_version > 客户端版本` → `client_too_old`。不匹配时阻止业务并明确提示升级哪一端。

### 3.6 播放与 Range 鉴权

- `playtoken.Claims` 增加 `TokenID string`；新增 `SignDesktop`（payload `uid|acct|file|exp|tokenID`）与 `SignShareDesktop`（`s|uid|acct|share|file|exp|tokenID`）。Web 沿用原 4/6 段格式（`TokenID` 为空）；旧 3/5 段格式继续拒绝。
- `httpapi` 新增上下文感知签发函数：请求带桌面鉴权上下文时用桌面格式 + 1 小时 TTL，否则 Web 格式 + 6 小时 TTL；替换全部 4 处签发点（`/api/play/{id}`、`/api/share/file`、视频预览 `previewShareVideo`、转存后播放 `signVideoResult`）。
- 播放代理（`routes_play.go`）与分享流（`share_stream.go`）在验签后调用统一校验：
  - 若请求来自 CS 入口（有桌面鉴权上下文）：`claims.TokenID` 必须非空且等于当前 Bearer token ID，否则 401 `invalid_token`。
  - 若 `claims.TokenID` 非空：查库校验该 token 存在、未撤销、未过期且 UID 匹配；撤销 → 401 `token_revoked`；过期 → 401 `token_expired`；其他 → 401 `invalid_token`。
  - `claims.TokenID` 为空的 Web stream 仅在网关入口可用。
- 每次 Range 请求都走上述校验，因此撤销后当前播放的下一段立即失败；已进入传输队列的 NAS 下载不读取 stream token，继续运行。

## 4. 桌面客户端设计（Wails v3）

### 4.1 模块结构

独立 Go 模块 `desktop/`（嵌套 `go.mod`，`replace fnos-pikpak => ..`），根目录 `go test ./...` 与 fpk 构建不受 Wails 依赖影响。

```
desktop/main.go                         Wails v3 应用入口（--version、窗口、生命周期）
desktop/internal/version                Version（ldflags 注入）
desktop/internal/credentials            系统凭据库抽象（Keychain / Credential Manager）+ 配置文件
desktop/internal/webui                  go:embed dist（由 make desktop-web 从 internal/webdist/dist 复制）
desktop/internal/localserver            本地 HTTP：静态资源、__client 端点、连接探测、反向代理
desktop/internal/update                 Ed25519 manifest 校验、版本比较、检查更新
desktop/tools/signmanifest              CI 生成 latest.json.sig
desktop/build/                          Wails v3 打包配置（Bundle ID top.hypnos.pikpak、应用名 PikPak、macOS 13+、icons.icns、ATS 本地网络）
```

### 4.2 凭据与 profile

- `SecretStore` 接口：`Get/Set/Delete(service, account)`；生产实现 `KeyringStore`（`github.com/zalando/go-keyring`），测试用 `MemStore`。Service = `top.hypnos.pikpak`，Account = `server:<规范化 server URL>`。
- 非敏感配置 `config.json`（`os.UserConfigDir()/PikPak/config.json`，0600 原子写）只存 `{"server_url":"..."}`；token 只存系统凭据库。单 active profile：切换服务器时写入新条目并尽力删除旧条目。
- `Save` 先写凭据库、失败时保持原配置不变；`Clear` 删除凭据与配置；缺失任一即视为未配置。

### 4.3 本地服务器与本地端点

- 仅监听 `127.0.0.1:0`（随机端口）；每次启动生成 128-bit 随机路径前缀 `/p/<32hex>`；只接受 Host 为 `127.0.0.1:<port>` / `localhost:<port>`，带 `Origin` 时必须同源；设置 `X-Content-Type-Options: nosniff`、`Referrer-Policy: no-referrer`。
- 路由（要求前缀，前缀外 404）：
  - 静态资源：`/` 返回注入脚本的 `index.html`（`window.__PIKPAK_DESKTOP__=true`、`window.__PIKPAK_CLIENT_VERSION__`），缺失带扩展名文件 404，其余无扩展名路径回退 index；资源哈希文件名长缓存，index `no-store`。
  - `GET {prefix}/__client/status` → `{configured, server_url, client_version, api_version}`（永不返回 token）。
  - `POST {prefix}/__client/connect` → 校验 `server_url`（仅 http/https，不带用户信息/查询/片段，规范化尾部斜杠），用临时请求 `GET {base}/api/desktop-token/self`（10 秒超时、不跟随重定向）验证 token 与版本；成功则保存凭据并更新内存连接；错误映射：`invalid_url`(400)、`invalid_token/token_expired/token_revoked`(401)、`server_too_old`(426)、`client_too_old/incompatible_version`(426)、`server_unreachable/upstream_error`(502)。
  - `POST {prefix}/__client/disconnect` → 清除凭据与内存连接。
  - `POST {prefix}/__client/update/check`、`POST {prefix}/__client/open-update`（见 4.5）。
  - `{prefix}/api/*` → 反向代理（见 4.4）。
- 连接表单输入的 token 只经过 WebView 一次；状态/响应/日志均不回显；表单提交后立即清空内存状态。

### 4.4 本地反向代理

- 使用 `httputil.ReverseProxy`（`FlushInterval: -1`），每次请求读取当前连接快照；上游地址 = 服务器 base URL（可含路径前缀）+ 请求 `/api/...`；保留查询串（含 stream token `?t=`）。
- 请求头改写：删除客户端传入的 `Authorization`、`Cookie`、`Origin`、`Referer` 与全部 `X-Trim-*`；设置 `Authorization: Bearer <token>` 与 `X-Client-Version`；保留 `Range`、`If-Range`、`Content-Type`、`Accept` 等。
- 传输层：`Proxy: nil`、`DisableCompression: true`、`ResponseHeaderTimeout: 30s`、`DialContext` 10s；不设整体响应超时。流式/206 原样转发，错误返回 JSON `server_unreachable` 502 且日志不含 token/查询串。
- 未连接时 `/api/*` 返回 503 `not_connected`。

### 4.5 更新检查

- 构建注入 `update.FeedURL` 与 `update.PublicKeyHex`（ed25519 公钥）。未配置任一 → `available:false, reason:"feed_not_configured"`。
- `latest.json`：`{version, published_at, notes, downloads: {"darwin-universal": url, "windows-x64": url}}`；签名文件 `latest.json.sig` 为 manifest 原始字节的 Ed25519 签名（base64）。客户端校验签名后再比较版本；平台无对应资产 → `no_asset`；仅 `https` 下载地址有效。
- 本地端点只在已验签且较新时记住下载 URL；`open-update` 只能打开该 URL，不接受前端任意 URL；通过注入的 `Opener`（系统浏览器）打开，由用户自行下载安装（v1 不做应用内自替换）。
- CI 在配置 `DESKTOP_UPDATE_ED25519_KEY` 时用 `desktop/tools/signmanifest` 生成签名并随 Release 上传；未配置时输出 warning 并跳过 manifest。

### 4.6 前端桌面模式

- `web/src/basePath.ts` 抽出 `basePathFromPathname`；`api.ts` 与 `desktop.ts` 共用。
- `web/src/desktop.ts`：`isDesktop()`、`desktopStatus/desktopConnect/desktopDisconnect/checkForUpdate/openUpdateDownload`、`isValidServerURL/normalizeServerURL`、`pickerMode(hostAvailable)`（桌面永远 `server`，不落到 `askPath` 的 `window.prompt`）、`DESKTOP_AUTH_EVENT`。`api.ts` 在收到桌面鉴权错误（401 `token_required/invalid_token/token_expired/token_revoked` 或 403 `user_inactive`）时派发事件，触发重连界面。
- `App.tsx`：桌面模式由 `DesktopGate` 包裹——未配置或鉴权失效显示 `DesktopConnect`（服务器地址 + token）；连接成功后渲染现有 `AccountProvider + Shell`。Web 模式不变。
- 设置页：
  - Web 模式新增「桌面客户端」卡片：列表、生成（明文仅显示一次 + 复制）、重新生成、撤销、状态（正常/即将到期 ≤14 天/已过期）、最后使用信息。
  - 桌面模式隐藏上述管理卡片，改为显示服务器地址、令牌名称/到期时间、客户端版本、检查更新、断开连接；并隐藏备份导出/导入与缓存导出/导入，注明「请在飞牛网页端操作」。
- 功能边界：`Player` 本机下载链接、`ImageViewer` 下载链接在桌面模式隐藏；`Files` 上传改用 `ServerBrowser`（多选服务端文件）→ 现有 `local_paths` 上传接口；`Settings` 下载目录改用 `ServerBrowser`（选目录）→ 现有 `download_dir` 设置与校验。`ServerBrowser` 复用 `/api/fs/folders` 与 `/api/fs/list`，纯路径逻辑放 `web/src/serverBrowser.ts`。
- 新 UI 文案全部同时提供 `zh-CN` 与 `en`，错误码在 `i18n.ts` 的 `errorMessages` 中补齐。

## 5. GitHub workflow 与发布

- 保留 `build-fpk.yml`；新增 `build-desktop.yml`：
  - 触发：`push.tags: ['[0-9]*', 'v[0-9]*']` 与 `workflow_dispatch.inputs.version`（x.y.z，经 `INPUT_VERSION` 环境变量传入 shell）；所有 `uses:` Action 固定到 40 位提交 SHA 并在行尾注释版本。
  - `test`（ubuntu）：前端构建 + `cd web && npm test` + `go test ./...`（含 `tools/ci` workflow/发布脚本测试）+ `go -C desktop test ./internal/... ./tools/...`。
  - `desktop-macos`（macos-15）：不安装 Wails CLI；使用与 Wails 模板等价的 `go build -tags production`（`MACOSX_DEPLOYMENT_TARGET=13.0`、`-mmacosx-version-min=13.0`）分别构建 amd64/arm64 后 `lipo` 合成 universal（arm64+x64），Bundle ID `top.hypnos.pikpak`、应用名 `PikPak`、最低 macOS 13.0（Go 1.27 最低支持版本）、图标 `desktop/build/darwin/icons.icns`（`CFBundleIconFile=icons`）、版本与 tag 一致；ad-hoc 签名并验证结构、架构、Info.plist、图标、`--version`；产出 `PikPak-<version>-macOS-universal.dmg`。
  - `desktop-windows`（windows-latest）：`GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -tags production`；先用 console 构建验证 `--version`，再产出 GUI exe 并验证 build 信息中版本与 GOARCH；产出 `PikPak-<version>-Windows-x64.zip`（含 exe 与未签名说明）。
  - `release`（仅 tag，`environment: release`，`contents: write`）：下载产物、生成 `SHA256SUMS`、SPDX JSON SBOM、按需生成 `latest.json` + `.sig`；通过共享脚本 `scripts/ci/release.sh ensure/upload` 挂到 Release：创建带重试并容忍并发 422，发布 job 共用 `release-<tag>` concurrency group，按各自 HTML marker 幂等追加桌面/fpk 发布说明段，不覆盖已有说明。
  - 未配置签名证书：不伪造签名状态；产物为未签名测试包，文档给出 macOS Gatekeeper 与 Windows SmartScreen 绕过步骤。
- 版本号目标：`2.8.0`（`Makefile VERSION`、`manifest`、`cscontract.MinClientVersion` 一致）。

## 6. 验收标准

### 6.1 自动化

- 根模块 `go test ./...` 全绿；新增：store token 测试、token 管理路由测试、CS 入口鉴权/版本/用户状态/管理路由隔离测试、playtoken 桌面格式测试、桌面 stream 绑定与 Range 撤销测试、cscontract 版本比较测试、用户状态缓存测试。
- `cd web && npm test` 全绿；新增 `basePath`、桌面模式、错误码映射、token 过期状态、服务端路径浏览器辅助、连接界面静态渲染测试。
- `cd desktop && go test ./internal/...` 全绿；新增凭据存储、URL 规范化、连接探测与错误映射、本机端点安全、代理鉴权头注入/头剥离/Range 206/流式 flush/错误映射、更新验签与平台选择、签名工具测试。
- `build-desktop.yml` 通过 `workflow_dispatch` 成功产出两个平台产物并通过版本/结构校验；配置更新密钥时生成可验证的 `latest.json` + `.sig`。

### 6.2 真机与端到端（详见 `docs/cs-acceptance.md`）

1. 飞牛安装 2.8.0 包后 8788 端口可达；无 token 与伪造 `X-Trim-Userid` 请求均 401；原网关 Web 功能与 stream 播放不受影响。
2. 网页「设置」可创建/重新生成/撤销 token，明文只出现一次；桌面端 token 无法访问管理接口。
3. macOS 与 Windows 客户端可连接（HTTP 及用户自建 HTTPS 反代）、浏览文件、从服务端浏览器选文件上传、选飞牛目录下载、播放视频并拖动进度条（Range 206）。
4. 撤销 token 后：下一个 API 请求立即 401；正在播放的视频下一个 Range 请求失败；已提交的 NAS 下载继续完成。
5. 版本不匹配：旧服务端提示升级飞牛应用；旧客户端收到 426 并提示升级客户端；均阻止业务操作。
6. 桌面端无本机下载/备份导出/缓存导出/导入入口、无 `window.prompt` 路径输入、无 token 管理入口；token 不出现在 WebView 存储、本地状态接口、日志与 URL 中。
7. 安装包轻量目标：产物 < 20MB，空闲内存 < 150MB（记录实测值）。

## 7. 不在本期范围

- Linux 桌面端、iOS/Android、应用商店分发。
- 从客户端本地上传到 PikPak、下载到客户端本机。
- 服务端内置 HTTPS/TLS 终止与证书管理（由用户反向代理负责）；自签证书 TOFU。
- 代码签名证书与公证（后续补充，结构与文档预留）。
- 多 profile 切换 UI、应用内自动替换安装。