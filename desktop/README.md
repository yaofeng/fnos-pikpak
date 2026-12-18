# PikPak 桌面客户端（Wails v3）

桌面客户端把现有 React 前端通过 `go:embed` 打进 Go 二进制，在 `127.0.0.1`
随机端口启动本地服务器，并由本地反向代理持有设备令牌、为 `/api/*` 注入
`Authorization: Bearer`。支持 macOS 13+（universal）与 Windows 10+（x64）。Go 1.27 工具链的最低支持系统为 macOS 13.0，桌面端最低系统统一为 13.0。

## 目录

- `main.go`：Wails v3 应用入口；`--version` 打印版本后退出。
- `internal/credentials`：OS 凭据库（Keychain / Credential Manager）+ `config.json`（只存服务器地址）。
- `internal/localserver`：本地 HTTP 服务器（静态资源、`__client/*`、`/api/*` 反向代理、连接探测、更新检查）。
- `internal/update`：Ed25519 签名的更新清单校验。
- `internal/webui`：嵌入的前端构建产物（`make desktop-web` 生成）。
- `build/`：Wails 应用元数据、macOS `Info.plist`（Bundle ID `top.hypnos.pikpak`，最低 macOS 13.0，允许本地网络）、`darwin/icons.icns`（`CFBundleIconFile=icons`，16–1024 多尺寸）与 `appicon.png`（1024×1024 macOS 模板主图）。
- `tools/signmanifest`：CI 生成 `latest.json.sig`。

## 构建

需要 Go 1.27。先构建前端并复制进桌面模块：

```bash
make desktop-web
```

### macOS（universal，未签名 ad-hoc）

```bash
cd desktop
make desktop-web -C ..
MACOSX_DEPLOYMENT_TARGET=13.0 CGO_CFLAGS="-mmacosx-version-min=13.0" CGO_LDFLAGS="-mmacosx-version-min=13.0" \
  CGO_ENABLED=1 GOOS=darwin GOARCH=amd64 go build -tags production -trimpath \
  -ldflags "-s -w -X fnos-pikpak/desktop/internal/version.Version=2.8.0" \
  -o build/bin/PikPak-amd64 .
MACOSX_DEPLOYMENT_TARGET=13.0 CGO_CFLAGS="-mmacosx-version-min=13.0" CGO_LDFLAGS="-mmacosx-version-min=13.0" \
  CGO_ENABLED=1 GOOS=darwin GOARCH=arm64 go build -tags production -trimpath \
  -ldflags "-s -w -X fnos-pikpak/desktop/internal/version.Version=2.8.0" \
  -o build/bin/PikPak-arm64 .
lipo -create -output build/bin/PikPak build/bin/PikPak-amd64 build/bin/PikPak-arm64
```

再组装 `PikPak.app`（`Info.plist`、图标、`codesign --force --deep --sign -`），
见 `.github/workflows/build-desktop.yml`。`build/config.yml` 与 `Info.plist`
保持 Wails 应用标识一致；v3.1.0 的 `wails3 build` 在没有 Taskfile 时不会直接
构建，因此 CI 使用与 Wails 模板等价的 `go build -tags production` 命令。

### Windows（x64）

```bash
cd desktop
go run .   # 仅开发；需要本机 WebView2 与 Go 工具链
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -tags production -trimpath \
  -ldflags "-s -w -H windowsgui -X fnos-pikpak/desktop/internal/version.Version=2.8.0" \
  -o build/bin/PikPak.exe .
```

图标资源由 `make desktop-icons`（`tools/deskicon`）从 `assets/icon-source.png` 生成并提交（`build/appicon.png`、`build/darwin/icons.icns`）。生成时按 macOS 应用图标模板处理：1024×1024 画布、居中 824×824 连续圆角（超椭圆）形状、四周 100px 透明留白、保留原图案与配色、四角透明；ICNS 16/32 使用原始 ARGB RLE（`ic04`/`ic05`，避免 macOS 把 `icp4`/`ic05` 中的 PNG 按原始数据解码成噪声），64–1024 使用 PNG 分块；可用 `go run ./tools/deskicon -preview-dir <dir>` 生成浅色/深色背景预览。macOS 上 `go test ./tools/deskicon` 会额外用 `iconutil -c iconset` 校验原生解码。

## 测试

```bash
cd desktop && go test ./internal/...
```

## 运行与真机验证

- 首次启动显示连接界面：输入服务端地址（默认 `http://<NAS>:8788`）与在飞牛
  网页「设置 → 桌面客户端」生成的设备令牌。
- 连接后进入现有文件页；播放视频并拖动进度条应看到本地代理转发的 206
  Range 请求。
- 真机验证步骤与记录见 `docs/cs-spike-report.md` 与 `docs/cs-acceptance.md`。

## 未签名说明

当前产物未配置代码签名证书：

- macOS：首次打开被 Gatekeeper 拦截，请在「系统设置 → 隐私与安全性」允许，或
  右键「打开」，或执行
  `xattr -dr com.apple.quarantine /Applications/PikPak.app`。
- Windows：SmartScreen 提示时选择「更多信息 → 仍要运行」。