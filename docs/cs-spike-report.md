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
  应用名 `PikPak`、`LSMinimumSystemVersion=13.0`、`NSAllowsLocalNetworking=true`；
  `desktop/build/config.yml` 与 `build/appicon.png` 保存应用元数据与图标。

### 2.1 最低 macOS 版本调整（验收问题 2）

验收测试在 macOS 构建时看到链接器警告：部分目标文件按 macOS 13.0 构建而尝试按更低版本链接。核对 Go 1.27 工具链源码（`cmd/link/internal/ld/macho.go`）确认 `macOS = macVersionFlag{13, 0, 0}` 是 Go 1.27 声明的最低支持 macOS 版本；对 Go 1.27 编译的纯 Go darwin 二进制检查 Mach-O `LC_BUILD_VERSION`，`minos` 同为 `13.0.0`。因此无法在保留 Go 1.27 的前提下真实支持更早的 macOS 版本，按决策统一为实际最低支持版本 **macOS 13.0**：`Info.plist` 的 `LSMinimumSystemVersion`、workflow 的 `MACOSX_DEPLOYMENT_TARGET` / `-mmacosx-version-min` 与校验断言、README/`docs/desktop-client.md`/`docs/cs-acceptance.md` 同步更新，并非仅压制警告。

### 2.2 应用图标

`tools/deskicon` 从 `assets/icon-source.png` 生成 `desktop/build/appicon.png`（1024×1024 主图）与 `desktop/build/darwin/icons.icns`：16/32 使用 macOS 可解码的原始 ARGB RLE 分块 `ic04`/`ic05`，64–1024 使用 PNG 分块 `ic12/ic07/ic13/ic09/ic10`。图标按 macOS 应用图标模板生成：1024 画布居中 824×824 超椭圆连续圆角形状、四周 100px 透明留白、四角透明、保留原图案与配色；每个尺寸在降采样后再次套用模板遮罩，保证小尺寸也没有直角底边。`Info.plist` 设置 `CFBundleIconFile=icons`，workflow 将 `icons.icns` 复制到 `PikPak.app/Contents/Resources/icons.icns` 并校验文件存在。`tools/deskicon` 测试逐尺寸校验四角/边缘透明、透明区域占比、ARGB 编码往返，并比对提交的 `icons.icns`/`appicon.png` 与生成结果一致；macOS 上还通过 `iconutil -c iconset` 做原生解码回归（Linux 跳过）。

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
## 6. 验收问题修复记录（2026-12-17）

- **发布竞态与发布说明保护**：新增 `scripts/ci/release.sh`（共享于 `build-fpk.yml` 与 `build-desktop.yml`），创建 Release 重试并处理 422 并发已创建；按 HTML 注释 marker 幂等追加各自发布说明段，保留已有说明；两个发布 job 使用同一 `release-<tag>` concurrency group 串行化。`tools/ci` 的 Go 测试用假 `gh` 覆盖创建/追加/保留/并发/重试/上传分支。
- **macOS 最低版本**：统一为 13.0（见 2.1）。
- **macOS 图标**：加入 `icons.icns`（见 2.2）。
- **Workflow 加固**：所有 Actions 固定到 40 位提交 SHA 并注释版本；移除未使用的 `WAILS_VERSION`；`workflow_dispatch` 的 `inputs.version` 经 `INPUT_VERSION` 环境变量传入；静态校验见 `tools/ci/workflows_test.go`。
- **桌面端旧认证 Toast**：`toast.ts` 新增 `clearAuthToasts()`，桌面端重新连接成功（`DesktopGate.onConnected`）时清理认证类错误 Toast；`toast.test.ts` 覆盖。
- **CS 鉴权失败请求日志**：`withDesktopToken` 在 401/403/426/5xx 拒绝时调用与正常请求一致的 `logRequest`（`route` 记为 `-`），成功请求仍保留 mux route；`desktop_auth_test.go` 覆盖。
