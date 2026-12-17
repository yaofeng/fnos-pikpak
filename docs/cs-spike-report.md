# CS 模式 Wails v3 桌面壳验证记录

**日期：** 2026-12-17
**状态：** 本地可验证项已通过；macOS / Windows 真机 GUI 验证因环境缺失标记为阻塞，交 Athena 安排。

## 1. 执行环境与阻塞

本次开发环境为 Linux x86_64 容器：

- 没有 macOS / Windows 真机或 runner。
- 未安装 `gtk4` / `webkitgtk-6.0` 开发库，`go install github.com/wailsapp/wails/v3/cmd/wails3@v3.1.0` 在 Linux 上因 cgo 依赖失败；原生 Linux 桌面窗口无法启动。
- 因此 Task 13 Step 2 的 macOS universal 打包与签名、Windows WebView2 运行、两端视频播放/拖动真机验证无法在本环境完成，需要 Athena 安排在 macOS / Windows 环境执行（或由 GitHub Actions workflow 运行产物后人工验证）。

## 2. Wails v3.1.0 实际 API 选择

已拉取 `github.com/wailsapp/wails/v3@v3.1.0` 并通过 `go doc` 核对：

- 入口：`application.New(application.Options{...})`，返回 `*application.App`。
- `application.Options` **没有** `Version` 字段；版本通过
  `-ldflags "-X fnos-pikpak/desktop/internal/version.Version=<version>"` 注入，并由
  `--version` 与前端 `__PIKPAK_CLIENT_VERSION__` 暴露。
- `application.WebviewWindowOptions.URL` 支持完整外部 URL（官方 `examples/events-bug`
  即使用 `URL: "https://wails.io"`），因此窗口直接加载本地服务器
  `http://127.0.0.1:<随机端口>/p/<32hex>/`，`window.location.pathname` 始终以
  `/p/<随机前缀>/` 开头，前端无需注入 API base。
- `application.Options.Assets.Handler` 挂载本地服务器 handler；
  `application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: true}`；
  退出时 `Options.OnShutdown` 调用 `srv.Close()`。
- 构建标签：`-tags production`（Wails 生产模式）。macOS 需要 `CGO_ENABLED=1`；
  Windows 可 `CGO_ENABLED=0` 交叉编译。
- `wails3 build` 在 v3.1.0 中默认走旧 Taskfile 流水线（或显式 `WAILS_EXP_USE_WAKE=1`
  的 `wails.yaml` 实验流水线）。本仓库不依赖 CLI/Taskfile，CI 与 `README` 使用与
  Wails 模板等价的 `go build -tags production` 命令，减少重复的模板文件。
- macOS 配置：`desktop/build/darwin/Info.plist` 设置 `CFBundleIdentifier=top.hypnos.pikpak`、
  应用名 `PikPak`、`LSMinimumSystemVersion=11.0`、`NSAllowsLocalNetworking=true`；
  `desktop/build/config.yml` 与 `build/appicon.png` 保存应用元数据与图标。

## 3. 本环境已验证项

| 项目 | 命令 | 结果 |
|---|---|---|
| 桌面模块单测 | `go -C desktop test ./internal/...` | PASS（credentials / localserver / update） |
| 前端构建并复制进嵌入目录 | `make desktop-web` | PASS（`desktop/internal/webui/dist/index.html` 与 `assets/` 已生成） |
| Windows x64 交叉编译 | `GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -tags production -trimpath -ldflags "-s -w -H windowsgui -X fnos-pikpak/desktop/internal/version.Version=2.8.0" -o build/bin/PikPak.exe .` | PASS，产物约 12.9 MB（< 20 MB 目标） |
| Windows 构建信息 | `go version -m build/bin/PikPak.exe` | `GOARCH=amd64`、`GOOS=windows`、`github.com/wailsapp/wails/v3 v3.1.0`、`-tags=production` |
| `--version` 行为 | Linux `-tags "production purego"` 构建后运行 `./PikPak --version` | 输出 `2.8.0` |
| 本地服务器静态资源/连接/代理/Range | `go -C desktop test ./internal/...` | PASS（含 206 Range、流式 flush、撤销 token 后 502/401 映射） |

## 4. 需在 macOS / Windows 真机完成的验证

1. macOS universal 构建：`lipo -archs` 含 `x86_64 arm64`；`codesign --verify --deep --strict` 通过（ad-hoc）；`PikPak.app/Contents/MacOS/PikPak --version` 输出 `2.8.0`；Info.plist 字段符合预期。
2. Windows：确认 `PikPak.exe` 为 x64，启动后显示连接界面而非白屏；用 `--version` 控制台构建或实际输出确认版本。
3. 启动应用首次显示连接界面，页面 URL 路径为 `/p/<32hex>/`。
4. 连接可用的 CS 服务端（`--cs-listen` + 网页「设置」生成令牌）：浏览文件；打开视频并多次拖动进度；服务端/代理日志可见带 `Authorization` 的 Range 206 请求。
5. 检查 WebView `localStorage`/`sessionStorage`、`__client/status` 响应与应用日志均不含 token。
6. 记录未签名包启动体验（macOS Gatekeeper、Windows SmartScreen）与空闲内存实测值（目标 < 150 MB）。

以上第 1–6 项未在本环境执行，属于 Task 13 Step 2 与验收清单 6.2 的真机阻塞项。

## 5. GitHub workflow 验证状态（Task 15）

- `.github/workflows/build-desktop.yml` 已完成，YAML 经本地 `python3 yaml.safe_load` 解析通过。
- 未执行 `gh workflow run build-desktop.yml`：`workflow_dispatch` 只在默认分支存在该 workflow 时可用，且触发 tag 构建/写入 Release 属于对外发布动作，本环境未推送至默认分支或创建 tag。
- 因此 `test`、`desktop-macos`、`desktop-windows` 三个 job 的实际 runner 运行、DMG/zip 产物大小与 SHA256SUMS/SBOM/`latest.json.sig` 的生成结果尚未在 GitHub Actions 上验证，标记为阻塞，交 Athena 在合并后通过 `workflow_dispatch` 安排验证。
- Workflow 使用与 Wails 模板等价的 `go build -tags production`（见第 2 节的 Ruling），不安装 `wails3` CLI；更新公钥通过 `DESKTOP_UPDATE_ED25519_PUBLIC_KEY` 注入构建，签名密钥通过 `DESKTOP_UPDATE_ED25519_KEY` 只在 release job 使用；两者都未配置时客户端提示 `feed_not_configured`、release 跳过 `latest.json` 并输出 warning。