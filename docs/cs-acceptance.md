# CS 模式（桌面客户端）端到端验收清单

对应设计 [`docs/superpowers/specs/2026-12-17-cs-mode-desktop-client-design.md`](superpowers/specs/2026-12-17-cs-mode-desktop-client-design.md)
第 6.2 节。真机验证部分需在真实 fnOS 设备、macOS 与 Windows 机器上执行；本仓库
开发环境无法完成的项目在「结果记录」中标注阻塞并在交付评论中交回 Athena 安排。

**测试环境**：fnOS 版本 `______`；PikPak 应用版本 `2.8.0`；NAS 地址 `______`；
macOS 设备/版本 `______`；Windows 设备/版本 `______`；执行人 `______`；日期 `______`。

## 1. 服务端入口与网关共存

| # | 步骤 | 预期 | 结果记录 |
|---|---|---|---|
| 1.1 | 在飞牛安装 2.8.0 包后查看应用日志 | 出现 `cs listening on ...`；默认 8788 端口可达（或按 `--cs-listen` / `PIKPAK_CS_LISTEN` 配置） | |
| 1.2 | `curl -sS -o /dev/null -w '%{http_code}' -H 'X-Trim-Userid: 1000' http://<NAS>:8788/api/health`（不带 token） | `401`，响应错误码 `token_required`（伪造网关身份头无效） | |
| 1.3 | 带有效 Bearer token 与 `X-Client-Version: 2.8.0` 请求 `GET /api/health` | `200`，含 `api_version: 1`、`min_client_version: "2.8.0"`、`capabilities` | |
| 1.4 | 在同一设备上从飞牛桌面打开原网页版并浏览/播放 | 原网关 Web 功能与 stream 播放不受影响；Unix socket 权限仍为 0600 | |
| 1.5 | 占用 8788 端口后重启应用 | 日志记录 `cs listen failed`，网关 Web 入口仍可正常打开（fail-soft） | |
| 1.6 | 检查响应头 | CS 入口无 `Access-Control-Allow-Origin` 等 CORS 头；`GET /` 返回 404（不提供 SPA） | |

## 2. Token 生命周期与越权

| # | 步骤 | 预期 | 结果记录 |
|---|---|---|---|
| 2.1 | 网页「设置 → 桌面客户端」创建令牌，填写设备名 | 返回令牌明文 `pkdt_<16hex>_<43字符>` 一次；列表不再显示明文；页面提示只显示一次 | |
| 2.2 | 关闭明文弹层后刷新页面/查数据库/日志 | 明文不再出现；数据库只有 SHA-256 摘要；日志无明文/摘要 | |
| 2.3 | 用桌面 token 调用 `GET/POST /api/desktop-tokens`（直连 CS 端口） | `404`（CS 入口未注册管理路由）；网关入口无 `X-Trim-Userid` 时 `401` | |
| 2.4 | 重新生成令牌 | 返回新明文；旧令牌下一次请求立即 `401 token_revoked`；新令牌可用 | |
| 2.5 | 撤销令牌 | 返回 `{"ok":true}`；该令牌下一次请求立即 `401 token_revoked`；再次撤销返回 404 | |
| 2.6 | 构造过期令牌（或等待/改库时间） | 返回 `401 token_expired` | |
| 2.7 | 用户停用与状态查询失败 | 停用用户返回 `403 user_inactive`；fnOS 状态查询失败（网关/权限/接口异常或响应缺失、`null`、`{}`、缺 `paths`、类型错误）返回 `503 user_status_unavailable` 且仍拒绝请求（fail closed）；合法空 `paths` 数组仍视为活跃；网关失败缓存 5 分钟，客户端取消/超时的请求不写入缓存并立即重试成功 | |
| 2.8 | 检查最后使用信息 | 记录最后使用时间（最多每分钟刷新一次）、IP、截断至 200 字节的 UA | |

## 3. 视频 Range 播放与撤销中断

| # | 步骤 | 预期 | 结果记录 |
|---|---|---|---|
| 3.1 | 桌面端播放较大视频，多次拖动进度条 | 正常播放与拖动；服务端/本地代理可见带 `Authorization` 的 Range 请求与 `206` 响应 | |
| 3.2 | 播放中在网页端撤销该设备的令牌 | 下一个 Range 请求立即 `401 token_revoked`，播放中断 | |
| 3.3 | 用 token A 的 Bearer 请求为 token B 签发的 stream URL | `401 invalid_token` | |
| 3.4 | 桌面端播放信息签发 | stream token 绑定桌面 token ID，TTL 约 1 小时；Web 端仍为 6 小时且格式不变 | |
| 3.5 | 分享内视频播放/预览（桌面端） | 桌面 stream 与分享 stream 均需要 Bearer 且绑定 token ID；撤销后分段失败 | |

## 4. 已提交下载继续运行

| # | 步骤 | 预期 | 结果记录 |
|---|---|---|---|
| 4.1 | 在桌面端发起一个 PikPak 文件下载到飞牛授权目录 | 进入服务端下载队列并开始传输 | |
| 4.2 | 下载进行中撤销桌面端令牌 | 新 API/播放请求立即失败；已提交的 NAS 下载任务继续完成 | |

## 5. 版本交叉

| # | 步骤 | 预期 | 结果记录 |
|---|---|---|---|
| 5.1 | 旧客户端（`X-Client-Version: 2.7.1`）或缺少版本头请求 CS 入口 | `426`，错误码 `client_too_old` / `client_version_required`，正文含 `min_client_version`；不执行业务 | |
| 5.2 | 新客户端连接不含 CS 入口/无 `api_version` 的旧飞牛服务端 | 客户端提示「服务端版本过低，请升级飞牛应用」（`server_too_old`）并阻止业务 | |
| 5.3 | 客户端连接 `min_client_version` 高于自身版本的服务端 | 提示「客户端版本过低，请升级桌面客户端」（`client_too_old`） | |
| 5.4 | 发版前交叉验证新旧端组合 | 至少验证 N/N+1 组合符合上述提示 | |

## 6. 功能边界

| # | 步骤 | 预期 | 结果记录 |
|---|---|---|---|
| 6.1 | 桌面端打开视频播放器与图片查看器 | 不显示本机「下载」链接/按钮 | |
| 6.2 | 桌面端打开设置 | 不显示备份导出/导入与缓存导出/导入，提示请在飞牛网页端操作；不显示 token 管理卡片，显示服务器地址、令牌信息、客户端版本、检查更新、断开连接 | |
| 6.3 | 桌面端上传文件 | 弹出服务端路径浏览器（`/api/fs/folders` + `/api/fs/list`），可多选服务端文件并进入现有上传队列；全过程不出现 `window.prompt` | |
| 6.4 | 桌面端点击「选择目录」设置默认下载目录 | 弹出服务端路径浏览器选择目录并写回设置；不出现 `window.prompt` | |
| 6.5 | macOS 非飞牛宿主下使用 | 上传/目录选择始终走服务端浏览器，不退化到路径输入弹窗 | |

## 7. Token 不泄露

| # | 步骤 | 预期 | 结果记录 |
|---|---|---|---|
| 7.1 | 桌面端连接后检查 WebView `localStorage` / `sessionStorage` / Cookie | 不含 `pkdt_` 令牌 | |
| 7.2 | 请求本地 `__client/status` | 只返回 `configured/server_url/client_version/api_version`，不含 token | |
| 7.3 | 检查客户端日志、服务端日志、代理日志 | 不含 token 明文、摘要或 stream token 查询串 | |
| 7.4 | 用其他本地进程/网页访问本地代理随机前缀 | 前缀不符 `404`；Host 非 `127.0.0.1:<port>`/`localhost:<port>` 或 Origin 不同源返回 `403` | |
| 7.5 | 检查代理转发头 | 客户端伪造的 `Authorization`、`Cookie`、`Origin`、`Referer`、`X-Trim-*` 被剥离；上游收到 `Authorization: Bearer <真实令牌>` 与 `X-Client-Version` | |

## 8. 反向代理 HTTPS 与网络边界

| # | 步骤 | 预期 | 结果记录 |
|---|---|---|---|
| 8.1 | 配置 Nginx/Caddy HTTPS 反代到 `127.0.0.1:8788`（保留 Range、`proxy_buffering off`） | 客户端填写 `https://` 地址可正常连接、浏览、播放与拖动 | |
| 8.2 | 客户端填写非法地址（非 http/https、带账号密码、query、fragment、`..`） | 本地端点返回 `400 invalid_url`，不保存配置 | |
| 8.3 | 上游 3xx/超时/拒绝连接 | 返回 `502 server_unreachable` 或 `upstream_error`，响应与日志不含 token | |

## 9. 未签名包启动体验

| # | 步骤 | 预期 | 结果记录 |
|---|---|---|---|
| 9.1 | macOS 首次打开未签名 DMG 中的应用 | 记录 Gatekeeper 提示与右键打开 / `xattr -dr com.apple.quarantine` 绕过步骤；启动后显示连接界面 | |
| 9.2 | Windows 首次运行未签名 exe | 记录 SmartScreen 提示与「更多信息 → 仍要运行」流程；启动后显示连接界面 | |

## 10. 安装包与资源实测

| # | 项目 | 目标 | 实测 | 结果记录 |
|---|---|---|---|---|
| 10.1 | macOS universal DMG 大小 | < 20 MB | `______ MB` | |
| 10.2 | Windows x64 zip/exe 大小 | < 20 MB | `______ MB` | |
| 10.3 | 桌面端空闲内存（macOS / Windows） | < 150 MB | `______ MB` | |
| 10.4 | 首次启动页面路径 | `/p/<32hex>/` | | |
| 10.5 | macOS 应用信息 | Bundle ID `top.hypnos.pikpak`、应用名 `PikPak`、最低 macOS 13.0、`--version` 与 tag 一致；`Contents/Resources/icons.icns` 存在且 `CFBundleIconFile=icons` | | |
| 10.6 | macOS 签名 | ad-hoc 签名且 `codesign --verify --deep --strict` 通过（无 Developer ID） | | |

## 11. GitHub workflow 产物

| # | 步骤 | 预期 | 结果记录 |
|---|---|---|---|
| 11.1 | 合并后通过 `gh workflow run build-desktop.yml -f version=2.8.0` 运行 | `test`（含 `tools/ci` workflow/发布脚本回归测试）、`desktop-macos`、`desktop-windows` 全绿 | |
| 11.2 | 下载 Actions artifacts | 含 `PikPak-2.8.0-macOS-universal.dmg` 与 `PikPak-2.8.0-Windows-x64.zip`，版本与输入一致 | |
| 11.3 | 推送版本 tag 后检查 Release | 资产含 DMG、zip（含未签名 README）、`SHA256SUMS`、`SBOM.spdx.json`；`build-fpk.yml` 仍产出 fpk，发布说明未被覆盖 | |
| 11.4 | 配置 `DESKTOP_UPDATE_ED25519_KEY` / `DESKTOP_UPDATE_ED25519_PUBLIC_KEY` 后构建 | Release 含 `latest.json` 与 `latest.json.sig`，客户端可验签并显示新版本；点击「打开下载页」打开验签通过的 URL | |
| 11.5 | 未配置更新密钥时 | release 输出 warning 并跳过 `latest.json`；客户端提示 `feed_not_configured`，不伪造签名成功 | |

## 12. 自动化证据

在执行真机清单前，以下自动化测试应全绿：

```bash
go test ./...
(cd web && npm test)
go -C desktop test ./internal/... ./tools/...
go build ./...
```