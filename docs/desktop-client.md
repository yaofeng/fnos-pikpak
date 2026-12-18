# 桌面客户端（CS 模式）使用与运维

桌面客户端（macOS / Windows）把现有 React 前端打包进 Wails v3 应用，通过独立
HTTP 入口连接飞牛 NAS 上的 PikPak 服务端。服务端仍部署在飞牛上，网页版功能不变。
设计见 [`docs/superpowers/specs/2026-12-17-cs-mode-desktop-client-design.md`](superpowers/specs/2026-12-17-cs-mode-desktop-client-design.md)。

## 1. 服务端启用 CS 入口

服务端监听独立 TCP 端口，默认 `:8788`（仅 fnOS socket 模式）：

- 默认：未传 `--listen` 时自动监听 `:8788`。
- 覆盖地址：`./pikpak --cs-listen 0.0.0.0:8788` 或环境变量 `PIKPAK_CS_LISTEN=0.0.0.0:8788`。
- 禁用：`--cs-listen off` 或 `PIKPAK_CS_LISTEN=off`。
- 开发模式（`--listen`）默认不启用 CS 入口，除非显式设置 `--cs-listen` / `PIKPAK_CS_LISTEN`。
- 启动成功日志：`cs listening on [::]:8788`（或配置的地址）。
- 端口被占用或监听失败只记录 `cs listen failed` 错误日志，**不影响原有飞牛网关 Web 入口**（fail-soft）。
- 安全边界：CS 入口只认 `Authorization: Bearer <token>`，不读取 `X-Trim-Userid`，
  不回退开发 UID，不输出 CORS，不提供 SPA 页面与 token 管理接口。

原飞牛网页入口（`/app/pikpak`，Unix socket + 网关身份头）保持不变。

## 2. 反向代理与 HTTPS

开发时可直接使用 `http://<NAS>:8788`。生产建议在 NAS 前加 Nginx/Caddy 终止 HTTPS，
客户端填写 `https://` 地址。代理需保留 Range、关闭响应缓冲，避免视频拖动卡顿。

### Nginx

```nginx
server {
    listen 443 ssl;
    server_name pikpak.example.com;
    ssl_certificate     /etc/nginx/certs/pikpak.crt;
    ssl_certificate_key /etc/nginx/certs/pikpak.key;

    location / {
        proxy_pass http://127.0.0.1:8788;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_buffering off;
        proxy_request_buffering off;
        proxy_read_timeout 3600s;
        # Range 请求头原样透传（Nginx 默认透传 Range / If-Range）
    }
}
```

### Caddy

```caddy
pikpak.example.com {
    reverse_proxy 127.0.0.1:8788 {
        flush_interval -1
    }
}
```

说明：

- `last_used_ip` 默认记录直连地址（`RemoteAddr`），不信任客户端伪造的 `X-Forwarded-For`；
  经反向代理后记录的是代理地址。`last_used_ua` 记录请求的 User-Agent（截断 200 字节）。
- 使用自签证书时需让客户端系统信任该证书，或在系统/浏览器层信任自建 CA。
- 反向代理不要改写或删除 `Authorization` 与 `X-Client-Version` 请求头。

## 3. Token 管理

入口：飞牛网页版 **设置 → 桌面客户端**（仅网页登录后的飞牛用户可用；桌面端 token
不能调用管理接口）。

- **生成令牌**：输入设备名（1–64 字符），响应中明文令牌只显示一次（`pkdt_<16hex>_<43字符>`），
  请立即复制到客户端。服务端只保存 SHA-256 摘要。
- **重新生成**：立即撤销旧令牌并签发同名新令牌，旧令牌下一次请求即 401。
- **撤销**：立即拒绝新请求与后续视频 Range 分段；已提交到 NAS 的下载任务继续运行。
- **有效期**：90 天，到期前 14 天界面提示「即将到期」，可手动重新生成。
- **授权范围**：绑定签发的飞牛用户，覆盖该用户当前及以后新增的所有 PikPak 账号，
  继承目录权限；不限制功能（token 管理除外）。
- 记录设备的创建时间、到期时间、最后使用时间/IP/UA；令牌明文和摘要不写日志。

## 4. 客户端连接与使用

支持平台：macOS 13+（universal：arm64 + x64）、Windows 10+（x64）。当前 Go 1.27 工具链与 Wails v3.1.0 的最低支持系统为 macOS 13.0，因此桌面端最低系统统一为 macOS 13.0，更早的 macOS 版本不再支持。

1. 首次启动进入连接界面：填写服务器地址（如 `http://192.168.1.10:8788` 或
   `https://pikpak.example.com`）与设备令牌，点击「连接服务器」。
2. 连接成功后进入现有文件页；本地 Go 代理持有令牌并向服务端注入
   `Authorization: Bearer` 与 `X-Client-Version`，WebView 不接触长期令牌。
3. 切换服务器：在桌面端 **设置 → 桌面客户端** 点击「断开连接」，重新输入服务器地址与令牌。
4. 令牌失效（撤销/过期/用户停用）时自动回到连接界面并提示原因。

### 未签名包的启动方式

当前发布产物未配置代码签名证书：

- **macOS**：首次打开被 Gatekeeper 拦截时，右键应用选择「打开」，或在终端执行
  `xattr -dr com.apple.quarantine /Applications/PikPak.app`。
- **Windows**：SmartScreen 提示时点击「更多信息 → 仍要运行」。

## 5. 桌面端功能边界

桌面客户端**不操作客户端本机文件**：

- 隐藏播放器本机「下载」链接与图片查看器下载按钮。
- 隐藏备份导出/导入与缓存导出/导入（设置页注明请在飞牛网页端操作）。
- 上传文件选择与默认下载目录选择改用**服务端路径浏览器**（复用 `/api/fs/folders`
  与 `/api/fs/list`），不会回退到 `window.prompt`。
- 下载仍由服务端队列写入飞牛授权目录。
- 桌面端不显示 token 管理卡片，改为显示服务器地址、令牌名称/到期时间、客户端版本、
  检查更新与断开连接。

## 6. 手动更新

- 客户端 **设置 → 桌面客户端 → 检查更新** 拉取 `latest.json` 与 `latest.json.sig`，
  使用构建时注入的 Ed25519 公钥验签后比较版本。
- 未注入 `UpdateFeedURL` 或 `PublicKeyHex` 时提示 `feed_not_configured`，用户从
  GitHub Releases 手动下载。
- 只有验签通过且版本较新、且对应平台下载地址为 `https` 时才显示「打开下载页」；
  点击后由系统浏览器打开该地址，由用户手动下载安装（v1 不做应用内自替换）。
- Manifest 格式：

```json
{
  "version": "2.9.0",
  "published_at": "2026-12-20T00:00:00Z",
  "notes": "release notes",
  "downloads": {
    "darwin-universal": "https://github.com/yaofeng/fnos-pikpak/releases/download/v2.9.0/PikPak-2.9.0-macOS-universal.dmg",
    "windows-x64": "https://github.com/yaofeng/fnos-pikpak/releases/download/v2.9.0/PikPak-2.9.0-Windows-x64.zip"
  }
}
```

- `latest.json.sig` 为 manifest 原始字节的 Ed25519 签名（base64）。
- CI 构建注入：`-X fnos-pikpak/desktop/internal/update.FeedURL=<url>` 与
  `-X fnos-pikpak/desktop/internal/update.PublicKeyHex=<64 hex>`（公钥来自仓库 Secret
  `DESKTOP_UPDATE_ED25519_PUBLIC_KEY`）；release job 使用 Secret
  `DESKTOP_UPDATE_ED25519_KEY`（32 字节种子的 hex）运行 `desktop/tools/signmanifest`
  生成签名。未配置签名密钥时 release 输出 warning 并跳过 `latest.json`。

## 7. 故障排查

| 现象 | 可能原因与处理 |
|---|---|
| 无法连接服务器（`server_unreachable`） | NAS 地址/端口不通、防火墙拦截 8788，或反代地址/证书不受信；先在浏览器或 `curl` 验证 `POST/GET /api/desktop-token/self` |
| `token_required` / `invalid_token` | 未填令牌或令牌错误；在网页「设置 → 桌面客户端」重新生成 |
| `token_expired` / `token_revoked` | 令牌过 90 天或被撤销/重新生成；重新生成后在客户端重新连接 |
| `client_too_old` | 客户端版本低于服务端要求（`min_client_version`），升级桌面客户端 |
| `server_too_old` | 飞牛应用未升级或端口不是 CS 入口（旧版本没有该入口），升级飞牛应用 |
| `user_inactive` | 飞牛用户已停用或不存在（403）；恢复用户后重试 |
| `user_status_unavailable` | 服务端暂时无法确认飞牛用户状态（503，fail closed；fnOS 网关不可用、权限不足、响应缺失/异常等）；网关失败会缓存 5 分钟，客户端取消/超时的探测不缓存、下一请求立即重试；持续失败请检查飞牛应用日志 |
| `fnos_unavailable` | 服务端未连上飞牛 Open API；确认应用运行在飞牛环境且权限正常 |
| 视频拖动卡顿/频繁失败 | 反向代理缓冲了 Range 响应或超时过短：配置 `proxy_buffering off`、足够长的 `proxy_read_timeout`，并确认透传 `Range` 头 |
| 桌面端选择路径时找不到「本机文件」 | 预期行为：桌面端使用服务端路径浏览器，上传/下载都针对飞牛目录 |
| 检查更新提示 `feed_not_configured` | 构建未注入更新源或公钥；从 Releases 手动下载，或按第 6 节配置构建注入 |
| macOS 提示应用已损坏/无法验证 | 未签名包被 Gatekeeper 拦截；右键打开或移除 quarantine 属性 |
| Windows 提示未知发布者 | 未签名包 SmartScreen 提示；选择「更多信息 → 仍要运行」 |