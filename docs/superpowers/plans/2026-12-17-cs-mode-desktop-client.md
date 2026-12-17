# CS 模式（桌面客户端）Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 为 fnos-pikpak 增加 CS 模式：服务端独立 token 鉴权 HTTP 入口与视频 Range 绑定校验，Wails v3 桌面客户端（macOS/Windows，内嵌现有 React 前端 + 本地 Go 反向代理），以及 GitHub Actions 桌面端打包发布。

**Architecture:** 服务端把现有路由抽成 `registerCommonRoutes`，网关入口保持不动，新增 `NewDesktopMux`（Bearer token 鉴权 + 版本协商 + 用户状态检查 + 注入 `fnos.Identity`）监听独立 TCP 端口（默认 `:8788`）；桌面客户端为独立 Go 模块 `desktop/`，Wails v3 窗口加载 `127.0.0.1:<随机端口>/p/<随机前缀>/` 上的内嵌前端，本地代理持有系统凭据库中的 token 并为 `/api/*` 注入 Bearer，`<video>` Range 请求也经代理转发。

**Tech Stack:** Go 1.27（根模块 `fnos-pikpak` + 嵌套模块 `desktop/`）、`modernc.org/sqlite`、Wails v3.1、`github.com/zalando/go-keyring`、React 19 + TypeScript + Vite + Vitest、GitHub Actions。

**Spec:** `docs/superpowers/specs/2026-12-17-cs-mode-desktop-client-design.md`

## Global Constraints

- 平台：仅 macOS 13+（universal：arm64 + x64；Go 1.27 工具链最低支持 macOS 13.0）与 Windows 10+（x64）；不做 Linux 桌面端与移动端。
- 服务端 CS 入口默认 `:8788`（仅在 fnOS socket 模式；`--cs-listen` / `PIKPAK_CS_LISTEN` 覆盖，`off`/空禁用）。
- CS 入口只认 `Authorization: Bearer <token>`；不读 `X-Trim-Userid`，不回退 `DevUID`，不输出 CORS 头，不注册 `/api/desktop-tokens*`、`/api/gateway/*`、SPA。
- Token：`pkdt_<16hex>_<43char base64url>`；TTL 90 天；明文仅响应一次；库内只存 SHA-256 hex；scope 默认 `full`（预留只读）；只在网关身份的「设置」页管理；撤销立即生效。
- Token 明文/摘要不得进入日志、URL、WebView 存储、本地 `__client/status` 响应；本地代理只把 token 发往用户配置的服务器地址。
- Stream token：桌面端 TTL 1 小时并绑定桌面 token ID；Web 端 TTL 6 小时、格式不变；每次 Range 请求校验撤销/过期与绑定。
- CS 请求必须带 `X-Client-Version`（`>= cscontract.MinClientVersion`），否则 426 并提示升级客户端；旧服务端（无 `api_version`/404）由客户端提示升级服务端。
- 桌面端不操作本机文件：隐藏播放器本机下载、图片下载、备份导出/导入、缓存导出/导入；上传/下载目录选择改用 `/api/fs/folders` + `/api/fs/list`；桌面端绝不落到 `window.prompt` 的 `askPath`。
- 凭据存 OS 凭据库（keyring service `top.hypnos.pikpak`，account `server:<normalized url>`）；非敏感配置存 `os.UserConfigDir()/PikPak/config.json`；单 active profile。
- 本地服务器只监听 `127.0.0.1` 随机端口，路径前缀 `/p/<32hex>` 每次启动随机；校验 Host/Origin；随机前缀外返回 404。
- Windows/macOS 产物不要求代码签名证书（macOS 仅 ad-hoc 签名）；未签名警告必须显式出现在文档与发布说明；应用名 `PikPak`，Bundle ID `top.hypnos.pikpak`。
- `internal/store/migrate.go` 只允许在数组末尾追加迁移；错误响应统一 `{"error":{"code":"...","message":"..."}}`；新 UI 文案同时补 `zh-CN` 与 `en`。
- 根模块 `go test ./...`、`cd web && npm test`、`cd desktop && go test ./internal/...` 必须全绿；`desktop/` 为嵌套模块，不引入根模块构建。
- 目标版本 `2.8.0`（`Makefile VERSION`、`manifest`、`cscontract.MinClientVersion` 一致）。

## Review Focus

- **播放中撤销 token**：用户撤销设备令牌后，下一个 Range 请求必须立即 401 `token_revoked`，不能因为 stream token 尚未过期而继续播放；已提交的 NAS 下载继续运行。由 Task 6 的 `TestDesktopStreamRevokedTokenFailsNextRange` 与验收清单覆盖。
- **新旧版本交叉**：旧飞牛包没有 CS 入口/`api_version` 时客户端必须提示升级服务端；旧客户端带 `X-Client-Version < 2.8.0` 时服务端必须 426 提示升级客户端，且不执行任何业务。由 Task 5 的 `TestDesktopMuxRejectsOldClientVersion` 与 Task 11 的 `TestLocalServerConnectMapsErrors` 覆盖。
- **无法带自定义头的媒体请求**：`<video>` 的 Range 与 `<img>` 缩略图在桌面端必须经本地代理获得 Bearer；CS 入口缺 Bearer 或 stream token 绑定到别的 token ID 时必须拒绝。由 Task 6 的 `TestDesktopStreamRequiresBearerAndBoundToken`、Task 12 的代理/Range 测试与 `TestDesktopMuxRequiresBearerToken` 覆盖。
- **桌面路径选择与功能边界**：桌面端选择下载目录/上传文件必须使用服务端浏览器，任何情况下不得回退 `window.prompt`；本机下载/备份/缓存导入导出入口必须隐藏。由 Task 7 的 `pickerMode` 测试、Task 10 的 `ServerBrowser` 测试与验收清单覆盖。
- **本地代理暴露与 token 泄露**：本机其他进程或网页不能通过随机前缀访问代理；代理必须覆盖伪造的 `Authorization`、剥离 `Cookie`/`X-Trim-*`；日志与 `__client/status` 不得含 token；连接失败错误不得回显 token。由 Task 11/12 的 Host/Origin/头注入/脱敏测试覆盖。

---

### Task 1: 共享契约与版本比较（`cscontract`）

**Files:**
- Create: `cscontract/contract.go`
- Create: `cscontract/version.go`
- Test: `cscontract/version_test.go`

**Interfaces:**
- Consumes: 无（仅标准库）。
- Produces:
  ```go
  package cscontract

  const (
      APIVersion          = 1
      MinClientVersion    = "2.8.0"
      HeaderClientVersion = "X-Client-Version"
      TokenPrefix         = "pkdt_"
      WebPlayTokenTTL     = 6 * time.Hour
      DesktopPlayTokenTTL = time.Hour
      ExpiryWarnDays      = 14
      ServiceName         = "top.hypnos.pikpak"
  )
  const TokenTTL = 90 * 24 * time.Hour

  const (
      CodeTokenRequired        = "token_required"
      CodeInvalidToken         = "invalid_token"
      CodeTokenExpired         = "token_expired"
      CodeTokenRevoked         = "token_revoked"
      CodeScopeForbidden       = "scope_forbidden"
      CodeUserInactive         = "user_inactive"
      CodeClientVersionRequired = "client_version_required"
      CodeClientTooOld         = "client_too_old"
      CodeServerTooOld         = "server_too_old"
      CodeIncompatibleVersion  = "incompatible_version"
      CodeNotConnected         = "not_connected"
      CodeServerUnreachable    = "server_unreachable"
      CodeInvalidURL           = "invalid_url"
      CodeUpstreamError        = "upstream_error"
      CodeBadRequest           = "bad_request"
      CodeBadName              = "bad_name"
      CodeNoUpdate             = "no_update"
  )

  func CompareVersions(a, b string) (int, bool)
  func VersionAtLeast(current, minimum string) bool
  ```

- [ ] **Step 1: 写失败测试**

`cscontract/version_test.go`：

```go
package cscontract

import "testing"

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"2.8.0", "2.8.0", 0},
		{"v2.8.0", "2.8.0", 0},
		{"2.8.0-1", "2.8.0", 0},
		{"2.8.1", "2.8.0", 1},
		{"2.10.0", "2.9.9", 1},
		{"2.7.1", "2.8.0", -1},
		{"2.8", "2.8.0", 0},
		{"2.8.0", "2.8.0-2", 0},
	}
	for _, c := range cases {
		got, ok := CompareVersions(c.a, c.b)
		if !ok || got != c.want {
			t.Fatalf("CompareVersions(%q,%q) = %d,%v want %d,true", c.a, c.b, got, ok, c.want)
		}
	}
	for _, bad := range []string{"", "dev", "2", "2.x.0", "2.8.0.x"} {
		if _, ok := CompareVersions(bad, "2.8.0"); ok {
			t.Fatalf("CompareVersions(%q) should be invalid", bad)
		}
	}
}

func TestVersionAtLeast(t *testing.T) {
	if !VersionAtLeast("2.8.0", "2.8.0") || !VersionAtLeast("v2.9.1", "2.8.0") {
		t.Fatal("expected true")
	}
	if VersionAtLeast("2.7.9", "2.8.0") || VersionAtLeast("", "2.8.0") || VersionAtLeast("dev", "2.8.0") {
		t.Fatal("expected false")
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./cscontract -v`
Expected: FAIL（`undefined: CompareVersions` 或包不存在）。

- [ ] **Step 3: 实现契约常量与版本比较**

`contract.go` 按上面 Produces 声明常量。`version.go`：
- `CompareVersions`：去掉前缀 `v`/`V`；按 `-` 切掉后缀；剩余部分按 `.` 切分，允许 2 或 3 段，每段必须是非负十进制数字，缺失的 patch 视为 0；逐段比较。
- `VersionAtLeast`：`CompareVersions(current, minimum)` 为 `ok && cmp >= 0`。

- [ ] **Step 4: 运行测试通过**

Run: `go test ./cscontract -v`
Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add cscontract/
git commit -m "feat(cs): add shared client/server contract and version comparison"
```

---

### Task 2: Store 的 `desktop_tokens` 表与读写

**Files:**
- Modify: `internal/store/migrate.go`（仅在 `migrations` 切片末尾追加）
- Create: `internal/store/desktop_tokens.go`
- Test: `internal/store/desktop_tokens_test.go`

**Interfaces:**
- Consumes: 现有 `Store.db`、`ErrNotFound`、`parseTime`、`now.UTC().Format(time.RFC3339Nano)` 约定。
- Produces:
  ```go
  type DesktopToken struct {
      ID         string
      UID        int
      Name       string
      Scope      string
      CreatedAt  time.Time
      ExpiresAt  time.Time
      LastUsedAt time.Time
      LastUsedIP string
      LastUsedUA string
      RevokedAt  time.Time
  }
  func (s *Store) CreateDesktopToken(ctx context.Context, t DesktopToken, tokenHash string) error
  func (s *Store) ListDesktopTokens(ctx context.Context, uid int) ([]DesktopToken, error)
  func (s *Store) GetDesktopToken(ctx context.Context, uid int, id string) (DesktopToken, error)
  func (s *Store) FindDesktopTokenByHash(ctx context.Context, tokenHash string) (DesktopToken, error)
  func (s *Store) TouchDesktopToken(ctx context.Context, id string, at time.Time, ip, ua string) error
  func (s *Store) RevokeDesktopToken(ctx context.Context, uid int, id string, at time.Time) error
  func (s *Store) RotateDesktopToken(ctx context.Context, uid int, id, newID, newHash string, now, expiresAt time.Time) (DesktopToken, error)
  ```

- [ ] **Step 1: 写失败测试**

`internal/store/desktop_tokens_test.go`：

```go
package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestDesktopTokensCreateListGetAndHashLookup(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	first := DesktopToken{ID: "aaaaaaaaaaaaaaaa", UID: 1000, Name: "MacBook", Scope: "full", CreatedAt: now, ExpiresAt: now.Add(90 * 24 * time.Hour)}
	second := DesktopToken{ID: "bbbbbbbbbbbbbbbb", UID: 1000, Name: "Windows", Scope: "full", CreatedAt: now.Add(time.Minute), ExpiresAt: now.Add(90 * 24 * time.Hour)}
	if err := s.CreateDesktopToken(ctx, first, "hash-1"); err != nil {
		t.Fatalf("create first: %v", err)
	}
	if err := s.CreateDesktopToken(ctx, second, "hash-2"); err != nil {
		t.Fatalf("create second: %v", err)
	}
	list, err := s.ListDesktopTokens(ctx, 1000)
	if err != nil || len(list) != 2 || list[0].ID != second.ID {
		t.Fatalf("list=%+v err=%v", list, err)
	}
	got, err := s.GetDesktopToken(ctx, 1000, first.ID)
	if err != nil || got.Name != "MacBook" || got.Scope != "full" {
		t.Fatalf("get=%+v err=%v", got, err)
	}
	if _, err := s.GetDesktopToken(ctx, 1001, first.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other uid err=%v", err)
	}
	byHash, err := s.FindDesktopTokenByHash(ctx, "hash-2")
	if err != nil || byHash.ID != second.ID || byHash.UID != 1000 {
		t.Fatalf("byHash=%+v err=%v", byHash, err)
	}
	if _, err := s.FindDesktopTokenByHash(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing hash err=%v", err)
	}
}

func TestDesktopTokensRevokeRotateAndTouch(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	first := DesktopToken{ID: "aaaaaaaaaaaaaaaa", UID: 1000, Name: "MacBook", Scope: "full", CreatedAt: now, ExpiresAt: now.Add(90 * 24 * time.Hour)}
	if err := s.CreateDesktopToken(ctx, first, "hash-1"); err != nil {
		t.Fatal(err)
	}
	if err := s.TouchDesktopToken(ctx, first.ID, now.Add(time.Minute), "192.168.1.5", "ua-1"); err != nil {
		t.Fatal(err)
	}
	touched, _ := s.GetDesktopToken(ctx, 1000, first.ID)
	if !touched.LastUsedAt.Equal(now.Add(time.Minute)) || touched.LastUsedIP != "192.168.1.5" || touched.LastUsedUA != "ua-1" {
		t.Fatalf("touched=%+v", touched)
	}
	if err := s.RevokeDesktopToken(ctx, 1001, first.ID, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other uid revoke err=%v", err)
	}
	if err := s.RevokeDesktopToken(ctx, 1000, first.ID, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	list, _ := s.ListDesktopTokens(ctx, 1000)
	if len(list) != 0 {
		t.Fatalf("revoked token still listed: %+v", list)
	}
	revoked, err := s.FindDesktopTokenByHash(ctx, "hash-1")
	if err != nil || revoked.RevokedAt.IsZero() {
		t.Fatalf("revoked by hash=%+v err=%v", revoked, err)
	}

	second := DesktopToken{ID: "cccccccccccccccc", UID: 1000, Name: "Windows", Scope: "full", CreatedAt: now, ExpiresAt: now.Add(90 * 24 * time.Hour)}
	if err := s.CreateDesktopToken(ctx, second, "hash-2"); err != nil {
		t.Fatal(err)
	}
	rotated, err := s.RotateDesktopToken(ctx, 1000, second.ID, "dddddddddddddddd", "hash-3", now.Add(time.Hour), now.Add(90*24*time.Hour))
	if err != nil || rotated.ID != "dddddddddddddddd" || rotated.Name != "Windows" || rotated.ExpiresAt.IsZero() {
		t.Fatalf("rotated=%+v err=%v", rotated, err)
	}
	oldRow, err := s.FindDesktopTokenByHash(ctx, "hash-2")
	if err != nil || oldRow.RevokedAt.IsZero() {
		t.Fatalf("old row=%+v err=%v", oldRow, err)
	}
	if _, err := s.FindDesktopTokenByHash(ctx, "hash-3"); err != nil {
		t.Fatalf("new hash lookup: %v", err)
	}
	if _, err := s.RotateDesktopToken(ctx, 1000, "missing", "eeeeeeeeeeeeeeee", "hash-4", now, now.Add(time.Hour)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rotate missing err=%v", err)
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/store -run TestDesktopToken -v`
Expected: FAIL（`Unknown function CreateDesktopToken` 或表不存在）。

- [ ] **Step 3: 追加迁移并实现 store**

在 `internal/store/migrate.go` 的 `migrations` 末尾追加 spec 3.2 的建表与索引 SQL（一字不改）。`desktop_tokens.go` 实现：
- 时间列使用 `RFC3339Nano` UTC 字符串；空时间写入 `''` 并在读取时用 `parseTime` 解析。
- `ListDesktopTokens`：`WHERE uid = ? AND revoked_at = '' ORDER BY created_at DESC, id DESC`。
- `GetDesktopToken`：`WHERE id = ? AND uid = ?`，无行返回 `ErrNotFound`。
- `FindDesktopTokenByHash`：`WHERE token_hash = ?`，返回含撤销/过期信息的行；不返回 hash。
- `TouchDesktopToken`：`UPDATE desktop_tokens SET last_used_at=?, last_used_ip=?, last_used_ua=? WHERE id=? AND revoked_at=''`。
- `RevokeDesktopToken`：事务内先 `SELECT ... WHERE id=? AND uid=?`，无行 `ErrNotFound`；`UPDATE ... SET revoked_at=?, revoked_reason='revoked' WHERE id=? AND revoked_at=''`（已撤销则保留原时间）。
- `RotateDesktopToken`：事务内读取旧行（校验 uid，否则 `ErrNotFound`），写旧行 `revoked_at=now, revoked_reason='rotated'`，插入新行（同 UID/Name/Scope，`created_at=now`，`expires_at=expiresAt`，`token_hash=newHash`），返回新行。

- [ ] **Step 4: 运行测试通过**

Run: `go test ./internal/store -run TestDesktopToken -v && go test ./internal/store`
Expected: PASS（含 `TestMigrationsAreIdempotent`）。

- [ ] **Step 5: 提交**

```bash
git add internal/store/migrate.go internal/store/desktop_tokens.go internal/store/desktop_tokens_test.go
git commit -m "feat(store): add desktop token table and lifecycle methods"
```

---

### Task 3: 服务端 token 管理路由（仅网关）

**Files:**
- Create: `internal/httpapi/desktop_tokens.go`
- Test: `internal/httpapi/desktop_tokens_test.go`
- Modify: `internal/httpapi/server.go`（在 `NewMux` 的 `inner` 上调用 `registerDesktopTokenRoutes(inner, deps)`，仅网关注册）

**Interfaces:**
- Consumes: `store.DesktopToken` 与 Task 2 方法；`cscontract.TokenPrefix`、`cscontract.TokenTTL`；现有 `writeJSON`、`writeError`、`requireJSONBody`、`fnos.IdentityFrom`。
- Produces:
  ```go
  func newDesktopToken() (id, plaintext, hash string, err error)
  func hashDesktopToken(token string) string
  func validDesktopTokenName(raw string) (string, bool)
  func registerDesktopTokenRoutes(mux *http.ServeMux, deps Deps)
  func desktopTokenJSON(t store.DesktopToken) map[string]any
  ```
  - `newDesktopToken`：`id` = 8 字节 crypto/rand 的 16 hex；明文 = `cscontract.TokenPrefix + id + "_" + base64.RawURLEncoding(32 字节随机数)`；`hash` = `hex(sha256(plaintext))`。
  - `desktopTokenJSON`：`id,name,scope,created_at,expires_at,last_used_at,last_used_ip,last_used_ua`；非零时间输出 `RFC3339`，零值输出 `""`。

- [ ] **Step 1: 写失败测试**

`internal/httpapi/desktop_tokens_test.go`：

```go
package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"fnos-pikpak/internal/cscontract"
)

func gatewayJSON(t *testing.T, h http.Handler, method, path, uid string, body any) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if uid != "" {
		req.Header.Set("X-Trim-Userid", uid)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec, out
}

func TestDesktopTokenCreateShowsPlaintextOnceAndStoresHash(t *testing.T) {
	deps, st := newAuthTestDeps(t, "http://127.0.0.1:1")
	h := NewMux(deps)

	rec, body := gatewayJSON(t, h, http.MethodPost, "/api/desktop-tokens", "1000", map[string]any{"name": "  MacBook  "})
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
	plain, _ := body["token"].(string)
	if !strings.HasPrefix(plain, cscontract.TokenPrefix) || body["name"] != "MacBook" {
		t.Fatalf("body=%v", body)
	}
	if _, ok := body["token_hash"]; ok {
		t.Fatalf("response leaked hash: %v", body)
	}
	if list, _ := st.ListDesktopTokens(t.Context(), 1000); len(list) != 1 || list[0].ID != body["id"] {
		t.Fatalf("store list=%+v body=%v", list, body)
	}
	if got, err := st.FindDesktopTokenByHash(t.Context(), hashDesktopToken(plain)); err != nil || got.ID != body["id"] {
		t.Fatalf("hash lookup=%+v err=%v", got, err)
	}
	if _, err := st.FindDesktopTokenByHash(t.Context(), plain); err == nil {
		t.Fatal("plaintext must not be stored as lookup key")
	}

	rec, listBody := gatewayJSON(t, h, http.MethodGet, "/api/desktop-tokens", "1000", nil)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), plain) {
		t.Fatalf("list status=%d body=%s", rec.Code, rec.Body)
	}
	items, _ := listBody["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items=%v", listBody)
	}
	exp, _ := time.Parse(time.RFC3339, items[0].(map[string]any)["expires_at"].(string))
	if d := time.Until(exp); d < 89*24*time.Hour || d > 91*24*time.Hour {
		t.Fatalf("expires_at = %v (ttl %v)", exp, d)
	}
}

func TestDesktopTokenManagementRequiresGatewayIdentity(t *testing.T) {
	deps, _ := newAuthTestDeps(t, "http://127.0.0.1:1")
	h := NewMux(deps)
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/desktop-tokens"},
		{http.MethodPost, "/api/desktop-tokens"},
		{http.MethodDelete, "/api/desktop-tokens/x"},
	} {
		rec, _ := gatewayJSON(t, h, tc.method, tc.path, "", map[string]any{"name": "x"})
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s status=%d", tc.method, tc.path, rec.Code)
		}
	}
}

func TestDesktopTokenOwnershipRevokeAndRotate(t *testing.T) {
	deps, _ := newAuthTestDeps(t, "http://127.0.0.1:1")
	h := NewMux(deps)

	_, created := gatewayJSON(t, h, http.MethodPost, "/api/desktop-tokens", "1000", map[string]any{"name": "Mac"})
	id := created["id"].(string)
	oldPlain := created["token"].(string)

	rec, _ := gatewayJSON(t, h, http.MethodDelete, "/api/desktop-tokens/"+id, "1001", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("other uid delete status=%d", rec.Code)
	}
	rec, _ = gatewayJSON(t, h, http.MethodPost, "/api/desktop-tokens/"+id+"/rotate", "1001", map[string]any{})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("other uid rotate status=%d", rec.Code)
	}

	rec, rotated := gatewayJSON(t, h, http.MethodPost, "/api/desktop-tokens/"+id+"/rotate", "1000", map[string]any{})
	if rec.Code != http.StatusOK || rotated["token"] == oldPlain || rotated["name"] != "Mac" {
		t.Fatalf("rotate status=%d body=%v", rec.Code, rotated)
	}
	if _, err := deps.Store.FindDesktopTokenByHash(t.Context(), hashDesktopToken(oldPlain)); err != nil {
		t.Fatalf("old token row should remain for revoked error: %v", err)
	}
	newID := rotated["id"].(string)
	rec, _ = gatewayJSON(t, h, http.MethodDelete, "/api/desktop-tokens/"+newID, "1000", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status=%d body=%s", rec.Code, rec.Body)
	}
	rec, _ = gatewayJSON(t, h, http.MethodDelete, "/api/desktop-tokens/"+newID, "1000", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("delete already revoked status=%d", rec.Code)
	}
}

func TestDesktopTokenNameValidation(t *testing.T) {
	deps, _ := newAuthTestDeps(t, "http://127.0.0.1:1")
	h := NewMux(deps)
	for _, name := range []string{"", "   ", strings.Repeat("a", 65), "bad\x00name"} {
		rec, body := gatewayJSON(t, h, http.MethodPost, "/api/desktop-tokens", "1000", map[string]any{"name": name})
		if rec.Code != http.StatusBadRequest || body["error"] == nil {
			t.Fatalf("name=%q status=%d body=%v", name, rec.Code, body)
		}
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/httpapi -run TestDesktopToken -v`
Expected: FAIL（路由 404 / 函数未定义）。

- [ ] **Step 3: 实现管理路由**

`internal/httpapi/desktop_tokens.go`：
- `registerDesktopTokenRoutes(mux, deps)` 注册：
  - `GET /api/desktop-tokens`：`id, _ := fnos.IdentityFrom(ctx)`；`ListDesktopTokens(ctx, id.UID)`；返回 `{"items": [...]}`。
  - `POST /api/desktop-tokens`：`requireJSONBody`；解析 `{"name": string}`；`validDesktopTokenName` 失败 → 400 `bad_name` "设备名称不能为空且不超过 64 个字符"；生成 token；`CreateDesktopToken(ctx, DesktopToken{ID: id, UID: uid, Name: name, Scope: "full", CreatedAt: now, ExpiresAt: now.Add(cscontract.TokenTTL)}, hash)`；`slog.Info("desktop_token", "event", "created", "uid", uid, "token_id", id, "name", name)`；返回 `desktopTokenJSON` + `"token": plaintext`。
  - `POST /api/desktop-tokens/{id}/rotate`：`requireJSONBody`；`newDesktopToken` 生成新 id/明文/hash；`RotateDesktopToken(uid, oldID, newID, newHash, now, now.Add(TTL))`；`ErrNotFound` → 404 `not_found`；审计日志 `event=rotated`；返回新 token JSON + `"token": plaintext`。
  - `DELETE /api/desktop-tokens/{id}`：`requireJSONBody`；`RevokeDesktopToken(uid, id, now)`；`ErrNotFound` → 404；审计日志 `event=revoked`；返回 `{"ok": true}`。
- 守卫：`deps.Store == nil` → 503 `not_configured`。
- 所有状态变更接口不记录请求体；日志不出现明文或 hash。

- [ ] **Step 4: 运行测试通过**

Run: `go test ./internal/httpapi -run TestDesktopToken -v && go test ./internal/httpapi`
Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add internal/httpapi/server.go internal/httpapi/desktop_tokens.go internal/httpapi/desktop_tokens_test.go
git commit -m "feat(api): add desktop token management routes on the gateway mux"
```

---

### Task 4: 飞牛用户状态检查（5 分钟缓存，fail closed）

**Files:**
- Create: `internal/fnos/userstatus.go`
- Test: `internal/fnos/userstatus_test.go`
- Create: `internal/httpapi/userstatus.go`
- Test: `internal/httpapi/userstatus_test.go`
- Modify: `internal/httpapi/server.go`（`Deps` 增加 `UserStatus UserStatusChecker` 字段）

**Interfaces:**
- Consumes: `fnos.Client.Call`、`fnos.IsForbidden`、`fnostest.StartGateway`、`fnostest.StartForbiddenGateway`。
- Produces:
  ```go
  // internal/fnos
  type UserState struct { Exists bool; Disabled bool }
  func (c *Client) GetUserState(ctx context.Context, uid int) (UserState, error)

  // internal/httpapi
  type UserStatusChecker interface {
      Active(ctx context.Context, uid int) (bool, error)
  }
  func NewCachedUserStatus(fetch func(context.Context, int) (bool, error), ttl time.Duration, now func() time.Time) UserStatusChecker
  func FnOSUserStatus(c *fnos.Client) func(context.Context, int) (bool, error)
  ```

- [ ] **Step 1: 写失败测试**

`internal/fnos/userstatus_test.go`：

```go
package fnos

import (
	"context"
	"testing"

	"fnos-pikpak/internal/fnostest"
)

func TestClientGetUserState(t *testing.T) {
	sock := fnostest.StartGateway(t, func(req string, data map[string]any) (int, string) {
		if req != "trim.user.getUserInfo" {
			return 1, ""
		}
		if data["uid"] == float64(1001) {
			return 0, `{"status":"disabled"}`
		}
		return 0, `{"status":"active"}`
	})
	c := &Client{SocketPath: sock, AppName: "pikpak", Token: func() string { return "test-token" }}
	st, err := c.GetUserState(context.Background(), 1000)
	if err != nil || !st.Exists || st.Disabled {
		t.Fatalf("active state=%+v err=%v", st, err)
	}
	st, err = c.GetUserState(context.Background(), 1001)
	if err != nil || !st.Exists || !st.Disabled {
		t.Fatalf("disabled state=%+v err=%v", st, err)
	}
}

func TestClientGetUserStateForbiddenIsError(t *testing.T) {
	sock := fnostest.StartForbiddenGateway(t)
	c := &Client{SocketPath: sock, AppName: "pikpak", Token: func() string { return "test-token" }}
	if _, err := c.GetUserState(context.Background(), 1000); err == nil {
		t.Fatal("expected error")
	}
}
```

`internal/httpapi/userstatus_test.go`：

```go
package httpapi

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestCachedUserStatusCachesWithinTTL(t *testing.T) {
	calls := 0
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	checker := NewCachedUserStatus(func(context.Context, int) (bool, error) {
		calls++
		return true, nil
	}, 5*time.Minute, func() time.Time { return now })

	if ok, err := checker.Active(context.Background(), 1000); err != nil || !ok {
		t.Fatalf("active=%v err=%v", ok, err)
	}
	now = now.Add(4*time.Minute + 59*time.Second)
	if ok, _ := checker.Active(context.Background(), 1000); !ok || calls != 1 {
		t.Fatalf("calls=%d", calls)
	}
	now = now.Add(time.Second)
	if _, _ = checker.Active(context.Background(), 1000); calls != 2 {
		t.Fatalf("calls after ttl=%d", calls)
	}
}

func TestCachedUserStatusFailClosedAndRecovers(t *testing.T) {
	calls := 0
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	fail := true
	checker := NewCachedUserStatus(func(context.Context, int) (bool, error) {
		calls++
		if fail {
			return false, errors.New("fnos down")
		}
		return true, nil
	}, 5*time.Minute, func() time.Time { return now })

	if ok, err := checker.Active(context.Background(), 1000); ok || err == nil {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	now = now.Add(time.Minute)
	if ok, _ := checker.Active(context.Background(), 1000); ok || calls != 1 {
		t.Fatalf("error should be cached: ok=%v calls=%d", ok, calls)
	}
	fail = false
	now = now.Add(5 * time.Minute)
	if ok, err := checker.Active(context.Background(), 1000); !ok || err != nil || calls != 2 {
		t.Fatalf("ok=%v err=%v calls=%d", ok, err, calls)
	}
}

func TestFnOSUserStatusNilClientIsActive(t *testing.T) {
	ok, err := FnOSUserStatus(nil)(context.Background(), 1000)
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/fnos -run TestClientGetUserState -v && go test ./internal/httpapi -run 'TestCachedUserStatus|TestFnOSUserStatus' -v`
Expected: FAIL（未定义）。

- [ ] **Step 3: 实现适配与缓存**

- `internal/fnos/userstatus.go`：`GetUserState` 调 `c.Call(ctx, "trim.user.getUserInfo", map[string]any{"uid": uid}, &out)`，`out` 为 `struct { Status string; Disabled bool }`；`Disabled || status 为 disabled/inactive` → `UserState{Exists: true, Disabled: true}`；否则 `{Exists: true}`。注释注明：真机验证后若能力名或字段不同，只改本文件。
- `internal/httpapi/userstatus.go`：
  - `NewCachedUserStatus`：`sync.Mutex` 的 `map[int]statusEntry{active bool; err error; at time.Time}`；命中且 `now.Sub(at) < ttl` 直接返回；否则调用 `fetch` 并缓存（成功与失败都缓存）；`fetch` 返回 `(false,nil)` 也按 inactive 缓存。
  - `FnOSUserStatus(c)`：`c == nil` → 永远 `(true, nil)`（开发模式）；否则调用 `GetUserState`，返回 `(st.Exists && !st.Disabled, err)`。
  - `internal/httpapi/server.go` 的 `Deps` 增加 `UserStatus UserStatusChecker`。

- [ ] **Step 4: 运行测试通过**

Run: `go test ./internal/fnos ./internal/httpapi -run 'TestClientGetUserState|TestCachedUserStatus|TestFnOSUserStatus' -v`
Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add internal/fnos/userstatus.go internal/fnos/userstatus_test.go internal/httpapi/userstatus.go internal/httpapi/userstatus_test.go
git commit -m "feat(cs): add cached fail-closed fnOS user status checker"
```

---

### Task 5: 独立端口入口、token 中间件与版本协商（关键验证 #1）

**Files:**
- Modify: `internal/fnos/identity.go`（导出 `WithIdentityContext`）
- Modify: `internal/httpapi/server.go`（抽取 `PrepareDeps`、`registerCommonRoutes`，新增 `NewDesktopMux`，扩展 `/api/health`）
- Modify: `internal/httpapi/routes_play.go`、`internal/httpapi/share_stream.go`（stream 路由注册改为可变前缀参数，供两个入口复用）
- Create: `internal/httpapi/desktop_auth.go`
- Test: `internal/httpapi/desktop_auth_test.go`
- Modify: `cmd/pikpak/main.go`、新增 `cmd/pikpak/main_test.go`

**Interfaces:**
- Consumes: Task 1 契约常量、Task 2/3 token store 与管理路由、Task 4 `UserStatusChecker`。
- Produces:
  ```go
  // internal/fnos
  func WithIdentityContext(ctx context.Context, id Identity) context.Context

  // internal/httpapi
  func PrepareDeps(deps Deps) Deps
  func NewDesktopMux(deps Deps) http.Handler

  type desktopAuthInfo struct { TokenID string; UID int; Scope string }
  func withDesktopAuth(ctx context.Context, info desktopAuthInfo) context.Context
  func desktopAuthFrom(ctx context.Context) (desktopAuthInfo, bool)

  // route registration helpers (signature change only)
  func registerStreamRoutesPlay(mux *http.ServeMux, deps Deps, prefixes ...string)
  func registerShareStreamRoutes(mux *http.ServeMux, deps Deps, prefixes ...string)

  // cmd/pikpak
  func resolveCSListen(csFlag, envVal, devListen string) string
  ```

- [ ] **Step 1: 写失败测试**

`internal/httpapi/desktop_auth_test.go`（节选核心断言）：

```go
package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"fnos-pikpak/internal/cscontract"
)

type fakeUserStatus struct {
	active bool
	err    error
}

func (f fakeUserStatus) Active(context.Context, int) (bool, error) { return f.active, f.err }

func createDesktopTokenForTest(t *testing.T, deps Deps, uid int, id, plaintext string, expiresAt time.Time) {
	t.Helper()
	if err := deps.Store.CreateDesktopToken(t.Context(), store.DesktopToken{
		ID: id, UID: uid, Name: "Test " + id, Scope: "full",
		CreatedAt: time.Now().UTC(), ExpiresAt: expiresAt,
	}, hashDesktopToken(plaintext)); err != nil {
		t.Fatal(err)
	}
}

func desktopReq(h http.Handler, method, path, token, version string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if version != "" {
		req.Header.Set(cscontract.HeaderClientVersion, version)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestDesktopMuxRequiresBearerTokenAndIgnoresGatewayHeader(t *testing.T) {
	deps, _ := newAuthTestDeps(t, "http://127.0.0.1:1")
	h := NewDesktopMux(deps)

	req := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	req.Header.Set("X-Trim-Userid", "1000")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
	assertErrorCode(t, rec, "token_required")

	rec = desktopReq(h, http.MethodGet, "/api/me", "", "2.8.0")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing token status=%d", rec.Code)
	}
}

func TestDesktopMuxAcceptsValidTokenAndHealth(t *testing.T) {
	deps, _ := newAuthTestDeps(t, "http://127.0.0.1:1")
	bindTestUser(t, deps.Store, 1000)
	plain := "pkdt_aaaaaaaaaaaaaaaa_testtoken"
	id := "aaaaaaaaaaaaaaaa"
	createDesktopTokenForTest(t, deps, 1000, id, plain, time.Now().Add(time.Hour))
	h := NewDesktopMux(deps)

	rec := desktopReq(h, http.MethodGet, "/api/me", plain, "2.8.0")
	if rec.Code != http.StatusOK || rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("status=%d headers=%v body=%s", rec.Code, rec.Header(), rec.Body)
	}
	rec = desktopReq(h, http.MethodGet, "/api/health", plain, "2.8.0")
	var health map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &health)
	if rec.Code != http.StatusOK || health["api_version"] != float64(1) || health["min_client_version"] != cscontract.MinClientVersion {
		t.Fatalf("health=%v", health)
	}
	rec = desktopReq(h, http.MethodGet, "/", plain, "2.8.0")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("CS entry must not serve SPA: %d", rec.Code)
	}
}

func TestDesktopMuxRejectsOldClientVersion(t *testing.T) {
	deps, _ := newAuthTestDeps(t, "http://127.0.0.1:1")
	plain := "pkdt_aaaaaaaaaaaaaaaa_testtoken"
	createDesktopTokenForTest(t, deps, 1000, "aaaaaaaaaaaaaaaa", plain, time.Now().Add(time.Hour))
	h := NewDesktopMux(deps)

	for _, version := range []string{"", "2.7.1", "not-a-version"} {
		rec := desktopReq(h, http.MethodGet, "/api/me", plain, version)
		if rec.Code != http.StatusUpgradeRequired {
			t.Fatalf("version=%q status=%d body=%s", version, rec.Code, rec.Body)
		}
		if !strings.Contains(rec.Body.String(), "min_client_version") {
			t.Fatalf("version=%q body=%s", version, rec.Body)
		}
	}
	if rec := desktopReq(h, http.MethodGet, "/api/me", plain, "2.8.0-1"); rec.Code != http.StatusOK {
		t.Fatalf("2.8.0-1 status=%d body=%s", rec.Code, rec.Body)
	}
}
```

（缺失版本断言错误码 `client_version_required`，过旧版本断言 `client_too_old`；两者 HTTP 状态统一为 **426**。）

继续在同一测试文件加：
- `TestDesktopMuxRejectsRevokedExpiredUnknownTokens`：未知 → 401 `invalid_token`；过期（`expiresAt=time.Now().Add(-time.Hour)`）→ 401 `token_expired`；撤销后下一次请求 → 401 `token_revoked`。
- `TestDesktopMuxRejectsInactiveUser`：`deps.UserStatus = fakeUserStatus{active:false}` → 403 `user_inactive`；`fakeUserStatus{err:errors.New("down")}` → 403 `user_inactive`；改为 `{active:true}` → 200。
- `TestDesktopMuxDoesNotExposeTokenManagement`：带有效 Bearer 调 `GET/POST /api/desktop-tokens` → 404；带 Bearer 但无 `X-Trim-Userid` 调 `NewMux` 的 `/api/desktop-tokens` → 401。
- `TestDesktopMuxSelfRoute`：`GET /api/desktop-token/self` 返回 `id/name/expires_at/api_version/server_version`，响应体不含明文与 `hash`。
- `TestDesktopMuxTouchesLastUsedThrottled`：先设 `last_used_at = now-2min` 请求后更新为近 1 分钟内；再立即请求，`last_used_at` 不变（节流）。
- `TestDesktopMuxRecordsIPAndUserAgent`：`RemoteAddr` IP 与截断到 200 字符的 UA 入库。

`cmd/pikpak/main_test.go`：

```go
package main

import "testing"

func TestResolveCSListen(t *testing.T) {
	cases := []struct {
		flag, env, dev, want string
	}{
		{"", "", "", ":8788"},
		{"", "", "127.0.0.1:8787", ""},
		{"", "127.0.0.1:9999", "", "127.0.0.1:9999"},
		{"off", "", "", ""},
		{"", "off", "", ""},
		{"127.0.0.1:18080", "127.0.0.1:9999", "", "127.0.0.1:18080"},
	}
	for _, c := range cases {
		if got := resolveCSListen(c.flag, c.env, c.dev); got != c.want {
			t.Fatalf("resolveCSListen(%q,%q,%q)=%q want %q", c.flag, c.env, c.dev, got, c.want)
		}
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./cmd/pikpak -v && go test ./internal/httpapi -run TestDesktopMux -v`
Expected: FAIL（`resolveCSListen`、`NewDesktopMux` 未定义）。

- [ ] **Step 3: 实现入口与中间件**

1. `internal/fnos/identity.go` 增加 `WithIdentityContext` 包装 `withIdentity`。
2. `internal/httpapi/server.go`：
   - 把现 `NewMux` 里 `deps` 默认值初始化（Accounts/Links/ShareSessions/ShareCache/Thumbs/Videos/PathCache/PlaySecret，以及 `if deps.UserStatus == nil { deps.UserStatus = NewCachedUserStatus(FnOSUserStatus(deps.Fnos), 5*time.Minute, time.Now) }`）抽成 `PrepareDeps(deps) Deps`，`NewMux` 与 `NewDesktopMux` 开头都调用它。
   - 抽出 `registerCommonRoutes(inner, deps)`：现有 `/api/health`、`/api/`、debug routes、Store 路由、Sessions 路由、Settings/VideoFavorite/DownloadHistory/Backup/WebSearch/Diag 路由；**不含** SPA `/`、gateway 路由、desktop token 管理路由、debug stream-probe。
   - `/api/health` 响应增加 `api_version: cscontract.APIVersion`、`min_client_version: cscontract.MinClientVersion`、`capabilities: map[string]bool{"desktop_tokens": true, "desktop_stream": true}`。
   - `NewMux`：`registerCommonRoutes` → `registerDesktopTokenRoutes` → `registerGatewayRoutes` → `inner.Handle("/", spaHandler())` → 原有 root stream 注册改为 `registerStreamRoutesPlay(root, deps, "", gatewayPrefix)` / `registerShareStreamRoutes(root, deps, "", gatewayPrefix)` → 原中间件包装不变。
   - `NewDesktopMux(deps) http.Handler`：`deps = PrepareDeps(deps)`；`mux := http.NewServeMux()`；`registerCommonRoutes(mux, deps)`；`mux.HandleFunc("GET /api/desktop-token/self", deps.desktopTokenSelf)`；`registerStreamRoutesPlay(mux, deps, "")`；`registerShareStreamRoutes(mux, deps, "")`；返回 `withDesktopToken(deps, withRequestLog(mux, logger))`。
   - `routes_play.go` 的 `registerStreamRoutesPlay(root, deps)` 改为 `registerStreamRoutesPlay(mux *http.ServeMux, deps Deps, prefixes ...string)`，遍历 `prefixes` 注册 `prefix+"/api/stream/{id}"`；`share_stream.go` 同理。
3. `internal/httpapi/desktop_auth.go`：
   - 顺序固定为：Bearer 解析 → 查库/撤销/过期/scope → `X-Client-Version` 检查 → `deps.UserStatus.Active` → 注入 `fnos.WithIdentityContext` 与 `withDesktopAuth` → 节流 `TouchDesktopToken`。无 token 的请求先得到 401，不会被版本检查抢先变成 426。
   - 错误码/状态：401 `token_required` / `invalid_token` / `token_expired` / `token_revoked`；403 `scope_forbidden` / `user_inactive`；426 `client_version_required` / `client_too_old`（响应含 `min_client_version`、`api_version`、`server_version`）；`deps.Store == nil` → 503 `not_configured`。
   - `clientIP(r)`：`net.SplitHostPort(r.RemoteAddr)` 的主机部分，解析失败用原值；不读 `X-Forwarded-For`。
   - `truncateUA`：截断 200 字节且不留非法 UTF-8（按 rune 截断）。
   - `desktopTokenSelf`：从 `desktopAuthFrom` 取 token id，`GetDesktopToken`，返回元数据 + 契约字段；不含明文/摘要。
4. `cmd/pikpak/main.go`：
   - 新增 `csListen := flag.String("cs-listen", "", "desktop (CS) HTTP listen address; default :8788 in fnOS socket mode; 'off' disables")`；`resolveCSListen(csListen, os.Getenv("PIKPAK_CS_LISTEN"), *listen)`。
   - 构造一次 `deps = httpapi.PrepareDeps(deps)`；`handler := httpapi.NewMux(deps)`；若 `csAddr != ""` 则 `desktopHandler := httpapi.NewDesktopMux(deps)`。
   - 启动监听：网关路径保持原逻辑；CS 监听 `net.Listen("tcp", csAddr)` 失败时 `slog.Error("cs listen failed", "addr", csAddr, "err", err)` 并继续（fail-soft）；成功打印 `cs listening on <addr>`，用 `http.Server{Handler: desktopHandler, ReadHeaderTimeout: 10*time.Second, IdleTimeout: 120*time.Second}` 提供服务（不设 WriteTimeout）。
   - 信号处理统一关闭两个 server；10 秒超时。

- [ ] **Step 4: 运行测试通过并做独立端口真实验证**

Run: `go test ./internal/httpapi ./internal/fnos ./cmd/pikpak ./internal/playtoken ./internal/store`
Expected: PASS（含既有 `/api/health`、stream 测试；`TestDesktopMuxRejectsOldClientVersion` 断言 426）。

独立端口验证（必须执行并记录输出）：

```bash
make web build
TRIM_PKGVAR=$(mktemp -d) ./dist/pikpak --socket /tmp/pikpak-smoke.sock --cs-listen 127.0.0.1:18788 &
sleep 1
# 无 token 且伪造网关头：必须 401 token_required
curl -sS -o /tmp/cs.out -w '%{http_code}\n' -H 'X-Trim-Userid: 1000' http://127.0.0.1:18788/api/health
# 网关 Unix socket 仍正常：必须 200
curl -sS --unix-socket /tmp/pikpak-smoke.sock -H 'X-Trim-Userid: 1000' http://localhost/api/health
kill %1
```

Expected: 第一条输出 `401` 且 `/tmp/cs.out` 的 `error.code == "token_required"`；第二条返回含 `api_version: 1` 的 JSON。`make web build` 若失败先查 `VERSION` 与前端依赖。

- [ ] **Step 5: 提交**

```bash
git add internal/fnos/identity.go internal/httpapi/server.go internal/httpapi/desktop_auth.go internal/httpapi/routes_play.go internal/httpapi/share_stream.go internal/httpapi/desktop_auth_test.go cmd/pikpak/main.go cmd/pikpak/main_test.go
git commit -m "feat(cs): add token-authenticated desktop listener with version negotiation"
```

---

### Task 6: 视频 Range 的桌面 token 绑定与撤销校验（关键验证 #2 服务端）

**Files:**
- Modify: `internal/playtoken/playtoken.go`、`internal/playtoken/playtoken_test.go`
- Create: `internal/httpapi/streamauth.go`
- Test: `internal/httpapi/streamauth_test.go`
- Modify: `internal/httpapi/routes_play.go`、`internal/httpapi/routes_share.go`、`internal/httpapi/video_prepare.go`、`internal/httpapi/share_stream.go`

**Interfaces:**
- Consumes: Task 1 契约 TTL；Task 5 `desktopAuthFrom`、`withDesktopAuth`、`desktopAuthInfo`、`NewDesktopMux`；Task 2 `GetDesktopToken`。
- Produces:
  ```go
  // internal/playtoken
  var ErrEmptyToken = errors.New("playtoken: token id is empty")
  // Claims gains TokenID string
  func SignDesktop(secret []byte, uid int, accountID, fileID, tokenID string, ttl time.Duration, now time.Time) (string, error)
  func SignShareDesktop(secret []byte, uid int, accountID, shareID, fileID, tokenID string, ttl time.Duration, now time.Time) (string, error)

  // internal/httpapi
  func signDriveStreamToken(ctx context.Context, deps Deps, uid int, accountID, fileID string, now time.Time) (string, error)
  func signShareStreamToken(ctx context.Context, deps Deps, uid int, accountID, shareID, fileID string, now time.Time) (string, error)
  func verifyDesktopStreamClaim(ctx context.Context, deps Deps, claims playtoken.Claims, now time.Time) error
  ```

- [ ] **Step 1: 写失败测试**

`internal/playtoken/playtoken_test.go` 追加：

```go
func TestSignDesktopVerifyRoundTrip(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	token, err := SignDesktop(secret, 1000, "acct-1", "f1", "tok1234567890abc", time.Hour, now)
	if err != nil {
		t.Fatalf("SignDesktop: %v", err)
	}
	claims, err := Verify(secret, token, now)
	if err != nil || claims.TokenID != "tok1234567890abc" || claims.FileID != "f1" {
		t.Fatalf("claims=%+v err=%v", claims, err)
	}
	shareToken, err := SignShareDesktop(secret, 1000, "acct-1", "VO1", "sf1", "tok1234567890abc", time.Hour, now)
	if err != nil {
		t.Fatalf("SignShareDesktop: %v", err)
	}
	claims, err = Verify(secret, shareToken, now)
	if err != nil || claims.TokenID != "tok1234567890abc" || claims.ShareID != "VO1" {
		t.Fatalf("share claims=%+v err=%v", claims, err)
	}
}

func TestSignDesktopRejectsEmptyTokenID(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	if _, err := SignDesktop(secret, 1000, "acct-1", "f1", "", time.Hour, now); !errors.Is(err, ErrEmptyToken) {
		t.Fatalf("err=%v", err)
	}
	if _, err := SignShareDesktop(secret, 1000, "acct-1", "VO1", "sf1", "", time.Hour, now); !errors.Is(err, ErrEmptyToken) {
		t.Fatalf("err=%v", err)
	}
}

func TestVerifyRejectsLegacyShareFiveSegment(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	token := signedToken(secret, "s|1000|acct-1|VO1|9999999999")
	if _, err := Verify(secret, token, now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err=%v", err)
	}
}
```

`internal/httpapi/streamauth_test.go`（依赖 Task 3 测试辅助 `createDesktopTokenForTest` 与现有 `newStreamEnv`）：

```go
package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"fnos-pikpak/internal/playtoken"
)

func TestDesktopPlayInfoMintsOneHourBoundToken(t *testing.T) {
	env := newStreamEnv(t, false)
	plain := "pkdt_aaaaaaaaaaaaaaaa_testtoken"
	id := "aaaaaaaaaaaaaaaa"
	createDesktopTokenForTest(t, env.deps, 1000, id, plain, time.Now().Add(time.Hour))
	h := NewDesktopMux(env.deps)

	req := httptest.NewRequest(http.MethodGet, "/api/play/f1", nil)
	req.Header.Set("Authorization", "Bearer "+plain)
	req.Header.Set("X-Client-Version", "2.8.0")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	streamURL := env.streamTarget(t, body)
	token := strings.TrimPrefix(streamURL, "/api/stream/f1?t=")
	claims, err := playtoken.Verify(env.deps.PlaySecret, token, time.Now())
	if err != nil || claims.TokenID != id {
		t.Fatalf("claims=%+v err=%v", claims, err)
	}
	if d := time.Until(claims.ExpiresAt); d < 55*time.Minute || d > 61*time.Minute {
		t.Fatalf("desktop ttl=%v", d)
	}
}

func TestDesktopStreamRequiresBearerAndBoundToken(t *testing.T) {
	env := newStreamEnv(t, false)
	plainA, idA := "pkdt_aaaaaaaaaaaaaaaa_tokA", "aaaaaaaaaaaaaaaa"
	plainB, idB := "pkdt_bbbbbbbbbbbbbbbb_tokB", "bbbbbbbbbbbbbbbb"
	createDesktopTokenForTest(t, env.deps, 1000, idA, plainA, time.Now().Add(time.Hour))
	createDesktopTokenForTest(t, env.deps, 1000, idB, plainB, time.Now().Add(time.Hour))
	h := NewDesktopMux(env.deps)

	playReq := httptest.NewRequest(http.MethodGet, "/api/play/f1", nil)
	playReq.Header.Set("Authorization", "Bearer "+plainA)
	playReq.Header.Set("X-Client-Version", "2.8.0")
	playRec := httptest.NewRecorder()
	h.ServeHTTP(playRec, playReq)
	var body map[string]any
	_ = json.Unmarshal(playRec.Body.Bytes(), &body)
	streamURL := env.streamTarget(t, body)

	// 无 Bearer：401 token_required
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, streamURL, nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no bearer status=%d body=%s", rec.Code, rec.Body)
	}
	// 用 token B 的 Bearer 取 token A 的流：401 invalid_token
	req := httptest.NewRequest(http.MethodGet, streamURL, nil)
	req.Header.Set("Authorization", "Bearer "+plainB)
	req.Header.Set("X-Client-Version", "2.8.0")
	req.Header.Set("Range", "bytes=0-99")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token status=%d body=%s", rec.Code, rec.Body)
	}
	// 正确 Bearer + Range：206
	req = httptest.NewRequest(http.MethodGet, streamURL, nil)
	req.Header.Set("Authorization", "Bearer "+plainA)
	req.Header.Set("X-Client-Version", "2.8.0")
	req.Header.Set("Range", "bytes=0-99")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || rec.Body.Len() != 100 {
		t.Fatalf("range status=%d len=%d body=%s", rec.Code, rec.Body.Len(), rec.Body)
	}
}

func TestDesktopStreamRevokedTokenFailsNextRange(t *testing.T) {
	env := newStreamEnv(t, false)
	plain, id := "pkdt_aaaaaaaaaaaaaaaa_tokA", "aaaaaaaaaaaaaaaa"
	createDesktopTokenForTest(t, env.deps, 1000, id, plain, time.Now().Add(time.Hour))
	h := NewDesktopMux(env.deps)

	// 签发流地址
	req := httptest.NewRequest(http.MethodGet, "/api/play/f1", nil)
	req.Header.Set("Authorization", "Bearer "+plain)
	req.Header.Set("X-Client-Version", "2.8.0")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	streamURL := env.streamTarget(t, body)

	rangeReq := func(start string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, streamURL, nil)
		r.Header.Set("Authorization", "Bearer "+plain)
		r.Header.Set("X-Client-Version", "2.8.0")
		r.Header.Set("Range", "bytes="+start)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if rec := rangeReq("0-99"); rec.Code != http.StatusPartialContent {
		t.Fatalf("first range status=%d", rec.Code)
	}
	if err := env.deps.Store.RevokeDesktopToken(t.Context(), 1000, id, time.Now()); err != nil {
		t.Fatal(err)
	}
	rec = rangeReq("100-199")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked range status=%d body=%s", rec.Code, rec.Body)
	}
	assertErrorCode(t, rec, "token_revoked")
}
```

另加一个 `TestSignShareStreamTokenBindsDesktopID`：直接用带 `desktopAuthInfo` 的 context 调 `signShareStreamToken`，`Verify` 后 `claims.TokenID == id`；Web context 下 `TokenID == ""` 且 TTL ≈ 6h。并确认现有 `TestStream*` 仍通过（Web 行为不变）。

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/playtoken -run 'TestSignDesktop|TestVerifyRejectsLegacyShareFive' -v && go test ./internal/httpapi -run 'TestDesktopPlayInfo|TestDesktopStream' -v`
Expected: FAIL（函数未定义 / 参数不匹配）。

- [ ] **Step 3: 实现绑定与校验**

1. `playtoken.go`：
   - `Claims` 增加 `TokenID string`。
   - `Sign`/`SignShare` 保持原格式（4/6 段）。
   - `SignDesktop`：校验 `accountID != ""`（`ErrEmptyAccount`）、`tokenID != ""`（`ErrEmptyToken`）；payload `uid|acct|file|exp|tokenID`。
   - `SignShareDesktop`：同样校验；payload `s|uid|acct|share|file|exp|tokenID`。
   - `Verify`：新增 5 段（drive，首段必须是数字 uid）与 7 段（`s` 开头）；5/7 段的 `tokenID` 必须非空且长度 ≤ 64；其余保持 4/6 段并返回 `TokenID: ""`；旧 3/5 段照旧拒绝。
2. `internal/httpapi/streamauth.go`：
   - `signDriveStreamToken` / `signShareStreamToken`：`if auth, ok := desktopAuthFrom(ctx); ok { return playtoken.SignDesktop(..., auth.TokenID, cscontract.DesktopPlayTokenTTL, now) }`；否则原 `Sign`/`SignShare` + `playTokenTTL`。
   - `verifyDesktopStreamClaim`：
     ```go
     if auth, ok := desktopAuthFrom(ctx); ok {
         if claims.TokenID == "" || claims.TokenID != auth.TokenID {
             return errStreamTokenInvalid
         }
     }
     if claims.TokenID == "" {
         return nil
     }
     if deps.Store == nil {
         return errStreamTokenInvalid
     }
     tok, err := deps.Store.GetDesktopToken(ctx, claims.UID, claims.TokenID)
     if err != nil {
         return errStreamTokenInvalid
     }
     if !tok.RevokedAt.IsZero() {
         return errStreamTokenRevoked
     }
     if !now.Before(tok.ExpiresAt) {
         return errStreamTokenExpired
     }
     return nil
     ```
   - `writeStreamTokenError(w, err)`：映射 401 `token_revoked` / `token_expired` / `invalid_token`。
3. 替换 4 处签发：
   - `routes_play.go` `/api/play/{id}` → `signDriveStreamToken(r.Context(), deps, id.UID, acct.ID, file.ID, time.Now())`。
   - `routes_share.go` `/api/share/file` → `signShareStreamToken(r.Context(), deps, id.UID, acct.ID, shareID, fileID, now)`。
   - `video_prepare.go` `previewShareVideo` → `signShareStreamToken(ctx, deps, uid, acctID, source.shareID, source.fileID, time.Now())`。
   - `video_prepare.go` `signVideoResult` 增加 `ctx context.Context` 参数，改用 `signDriveStreamToken(ctx, deps, uid, accountID, file.ID, time.Now())`，并更新所有调用点。
4. 两个 stream handler 在现有校验之后调用 `verifyDesktopStreamClaim`，失败时 `writeStreamTokenError` 返回。

- [ ] **Step 4: 运行测试通过**

Run: `go test ./internal/playtoken ./internal/httpapi -v`
Expected: PASS（新增与既有 stream/Range/分享测试全绿）。

- [ ] **Step 5: 提交**

```bash
git add internal/playtoken internal/httpapi/streamauth.go internal/httpapi/streamauth_test.go internal/httpapi/routes_play.go internal/httpapi/routes_share.go internal/httpapi/video_prepare.go internal/httpapi/share_stream.go
git commit -m "feat(cs): bind desktop stream tokens to device token and enforce revocation on Range"
```

---

### Task 7: 前端基础（basePath、desktop 模式、错误码、token 辅助）

**Files:**
- Create: `web/src/basePath.ts`
- Modify: `web/src/api.ts`、`web/src/api.test.ts`
- Create: `web/src/desktop.ts`、`web/src/desktop.test.ts`
- Create: `web/src/desktopTokens.ts`、`web/src/desktopTokens.test.ts`
- Modify: `web/src/i18n.ts`（`errorMessages` 新增错误码；不改现有文案）

**Interfaces:**
- Consumes: 现有 `request`/`apiFailure`、`errorText`、`getLang`、`notifyError`。
- Produces:
  ```ts
  // basePath.ts
  export function basePathFromPathname(pathname: string): string
  export const basePath: string

  // api.ts 继续 re-export basePath；新增：
  export const DESKTOP_AUTH_EVENT = 'pikpak:desktop-auth-required'

  // desktop.ts
  export const DESKTOP_AUTH_CODES: readonly string[]
  export function isDesktop(): boolean
  export function clientVersion(): string
  export function isDesktopAuthError(code: string): boolean
  export function isValidServerURL(raw: string): boolean
  export function normalizeServerURL(raw: string): string
  export function pickerMode(hostAvailableNow: boolean): 'server' | 'fnos' | 'dev-prompt'
  export type DesktopStatus = { configured: boolean; server_url: string; client_version: string }
  export type ClientTokenInfo = { id: string; name: string; scope: string; created_at: string; expires_at: string }
  export type ConnectResult = { server_url: string; server_version: string; api_version: number; token: ClientTokenInfo }
  export type UpdateResult = { available: boolean; current: string; latest?: string; notes?: string; download_url?: string; reason?: string }
  export class ClientError extends Error { code: string }
  export function desktopStatus(): Promise<DesktopStatus>
  export function desktopConnect(serverURL: string, token: string): Promise<ConnectResult>
  export function desktopDisconnect(): Promise<void>
  export function checkForUpdate(): Promise<UpdateResult>
  export function openUpdateDownload(): Promise<void>

  // desktopTokens.ts
  export type DesktopToken = { id: string; name: string; scope: string; created_at: string; expires_at: string; last_used_at: string; last_used_ip: string; last_used_ua: string }
  export type CreatedDesktopToken = DesktopToken & { token: string }
  export type TokenState = 'active' | 'expiring' | 'expired'
  export const EXPIRY_WARN_DAYS = 14
  export function daysUntilExpiry(expiresAt: string, now: Date): number
  export function tokenState(expiresAt: string, now: Date): TokenState
  ```

- [ ] **Step 1: 写失败测试**

`web/src/desktop.test.ts`：

```ts
import { describe, expect, test } from 'vitest'
import { basePathFromPathname } from './basePath'
import { isDesktopAuthError, isValidServerURL, normalizeServerURL, pickerMode } from './desktop'
import { tokenState, daysUntilExpiry } from './desktopTokens'

describe('basePathFromPathname', () => {
  test('gateway and desktop prefixes both resolve without a trailing slash', () => {
    expect(basePathFromPathname('/app/pikpak/')).toBe('/app/pikpak')
    expect(basePathFromPathname('/p/abcdef0123456789/')).toBe('/p/abcdef0123456789')
    expect(basePathFromPathname('/p/abcdef0123456789/index.html')).toBe('/p/abcdef0123456789')
    expect(basePathFromPathname('/')).toBe('')
  })
})

describe('server url validation', () => {
  test('accepts http/https base URLs and normalizes the trailing slash', () => {
    expect(isValidServerURL('http://192.168.1.10:8788')).toBe(true)
    expect(isValidServerURL('https://pikpak.example.com/')).toBe(true)
    expect(normalizeServerURL('https://pikpak.example.com/')).toBe('https://pikpak.example.com')
    expect(normalizeServerURL('http://nas:8788/base/')).toBe('http://nas:8788/base')
  })
  test('rejects other schemes, credentials, query and fragment', () => {
    for (const bad of ['ftp://nas:8788', 'http://user:pw@nas:8788', 'http://nas:8788?x=1', 'http://nas:8788/#/files', '', 'nas:8788']) {
      expect(isValidServerURL(bad)).toBe(false)
    }
  })
})

describe('desktop auth errors and pickers', () => {
  test('desktop auth codes are recognised', () => {
    expect(isDesktopAuthError('token_revoked')).toBe(true)
    expect(isDesktopAuthError('user_inactive')).toBe(true)
    expect(isDesktopAuthError('not_found')).toBe(false)
  })
  test('desktop always uses the server browser, never window.prompt', () => {
    expect(pickerMode(true)).toBe('server')
    expect(pickerMode(false)).toBe('server')
  })
})

describe('token state', () => {
  const now = new Date('2026-12-17T00:00:00Z')
  test('active / expiring within 14 days / expired', () => {
    expect(tokenState('2027-02-01T00:00:00Z', now)).toBe('active')
    expect(tokenState('2026-12-30T00:00:00Z', now)).toBe('expiring')
    expect(tokenState('2026-12-16T00:00:00Z', now)).toBe('expired')
    expect(daysUntilExpiry('2026-12-30T00:00:00Z', now)).toBe(13)
  })
})
```

`web/src/api.test.ts` 追加（顶部 import 补充 `vi`）：

```ts
test('dispatches the desktop auth event when the local proxy reports a dead token', async () => {
  vi.stubGlobal('window', {
    __PIKPAK_DESKTOP__: true,
    location: { pathname: '/p/abc/' },
    dispatchEvent: (e: Event) => events.push(e),
  })
  stubFetch(401, JSON.stringify({ error: { code: 'invalid_token', message: 'bad' } }))
  await apiGet('me').catch(() => undefined)
  expect((events[0] as CustomEvent).detail.code).toBe('invalid_token')
  vi.unstubAllGlobals()
})
```

（`pickerMode` 在 `isDesktop()` 为 true 时返回 `'server'`；测试需 `vi.stubGlobal('window', { __PIKPAK_DESKTOP__: true, location: { pathname: '/' } })` 包住 desktop 分支，并在 `afterEach` `vi.unstubAllGlobals()`；非桌面分支分别断言 `pickerMode(true) === 'fnos'`、`pickerMode(false) === 'dev-prompt'`。）

- [ ] **Step 2: 运行测试确认失败**

Run: `cd web && npm test -- src/desktop.test.ts src/api.test.ts`
Expected: FAIL（模块/函数不存在）。

- [ ] **Step 3: 实现前端基础**

1. `basePath.ts`：按 `api.ts` 现有逻辑抽出纯函数；`basePath` 在模块加载时计算。
2. `api.ts`：改为 `import { basePath } from './basePath'` 并 `export { basePath }`；在 `apiFailure` 中：
   ```ts
   if (isDesktop() && isDesktopAuthError(code) && typeof window !== 'undefined') {
     window.dispatchEvent(new CustomEvent(DESKTOP_AUTH_EVENT, { detail: { code, message } }))
   }
   ```
   `mark failure` 不改变现有 `notifyError` 行为。
3. `desktop.ts`：
   - `isDesktop()` 读 `(window as any).__PIKPAK_DESKTOP__ === true`；`clientVersion()` 读 `__PIKPAK_CLIENT_VERSION__`。
   - `isValidServerURL`/`normalizeServerURL`：用 `new URL`；仅 `http:`/`https:`；`username/password` 为空；`search`/`hash` 为空；`hostname` 非空；路径去尾部 `/`（`/` 变 `''`）；拒绝路径含 `..`。
   - `pickerMode(hostAvailableNow)`：`isDesktop() ? 'server' : hostAvailableNow ? 'fnos' : 'dev-prompt'`。
   - `localRequest<T>(path, init)`：`fetch(`${basePath}/__client/${path}`, { headers: { 'Content-Type': 'application/json' }, ...init })`；非 2xx 解析 `{"error":{code,message}}` 抛 `ClientError`；无 JSON 也抛 `ClientError('http_error')`。
   - `desktopStatus()` GET `status`；`desktopConnect(serverURL, token)` POST `connect` `{server_url: serverURL, token}`；`desktopDisconnect()` POST `disconnect` `{}`；`checkForUpdate()` POST `update/check` `{}`；`openUpdateDownload()` POST `open-update` `{}`。
4. `desktopTokens.ts`：`daysUntilExpiry` 用 `Math.ceil((expiry-now)/86400000)`；`tokenState`：`now >= expiry` → `expired`；`days <= EXPIRY_WARN_DAYS` → `expiring`；否则 `active`；无法解析日期按 `expired`。
5. `i18n.ts` 的 `errorMessages` 增加：`token_required`、`invalid_token`、`token_expired`、`token_revoked`、`scope_forbidden`、`user_inactive`、`client_version_required`、`client_too_old`、`server_too_old`、`incompatible_version`、`not_connected`、`server_unreachable`、`invalid_url`、`upstream_error`、`bad_name`，每个中英文各一条。

- [ ] **Step 4: 运行测试通过**

Run: `cd web && npm test`
Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add web/src/basePath.ts web/src/api.ts web/src/api.test.ts web/src/desktop.ts web/src/desktop.test.ts web/src/desktopTokens.ts web/src/desktopTokens.test.ts web/src/i18n.ts
git commit -m "feat(web): add desktop mode detection, client endpoints and token helpers"
```

---

### Task 8: Web 设置页的桌面令牌管理

**Files:**
- Create: `web/src/components/DesktopTokens.tsx`
- Test: `web/src/components/DesktopTokens.test.tsx`
- Modify: `web/src/pages/Settings.tsx`（在 `folders` 卡片后、`about` 卡片前插入 `<DesktopTokens />`）、`web/src/i18n.ts`、`web/src/index.css`（复用现有 `.card`/`.table`/`.actions`/`.notice`/`.modal-backdrop` 样式，必要时补少量类）

**Interfaces:**
- Consumes: Task 3 路由；Task 7 `isDesktop`、`DesktopToken`/`CreatedDesktopToken`、`tokenState`、`apiGet/apiPost/apiDelete`；`i18n`。
- Produces: 默认导出 `DesktopTokens` React 组件；`isDesktop()` 为 true 时返回 `null`。

- [ ] **Step 1: 写失败测试**

`web/src/components/DesktopTokens.test.tsx`：

```tsx
import { renderToStaticMarkup } from 'react-dom/server'
import { beforeEach, describe, expect, test, vi } from 'vitest'
import DesktopTokens from './DesktopTokens'
import { setLang } from '../i18n'

beforeEach(() => {
  vi.unstubAllGlobals()
  setLang('zh-CN')
})

describe('DesktopTokens', () => {
  test('web 模式渲染桌面客户端令牌卡片与生成入口', () => {
    const html = renderToStaticMarkup(<DesktopTokens />)
    expect(html).toContain('桌面客户端')
    expect(html).toContain('生成令牌')
    expect(html).toContain('生成的令牌只会显示一次')
  })
  test('桌面模式不渲染管理入口', () => {
    vi.stubGlobal('window', { __PIKPAK_DESKTOP__: true, location: { pathname: '/p/abc/' } })
    expect(renderToStaticMarkup(<DesktopTokens />)).toBe('')
  })
})
```

（组件在无数据时渲染卡片骨架与生成表单；明文弹层仅在有创建结果时出现，测试覆盖 helper 的过期状态与静态骨架。补充 `desktopTokens.test.ts` 中 `tokenState` 已覆盖 14 天提醒。）

- [ ] **Step 2: 运行测试确认失败**

Run: `cd web && npm test -- src/components/DesktopTokens.test.tsx`
Expected: FAIL（组件不存在）。

- [ ] **Step 3: 实现组件与接入**

- `DesktopTokens.tsx`：
  - 状态：`tokens`、`loading`、`busy`、`createName`、`created: CreatedDesktopToken | null`、`error`。
  - 挂载加载 `apiGet<{ items: DesktopToken[] }>('desktop-tokens')`。
  - 生成表单：输入设备名（placeholder「例如：家里的 MacBook」）；提交 `apiPost<CreatedDesktopToken>('desktop-tokens', { name })`；成功后 `setCreated`、清空输入、重新加载列表。
  - 明文弹层（`created` 非空时）：显示名称、`token` 明文（等宽字体，可选中）、复制按钮（`navigator.clipboard?.writeText`，失败提示手动复制）、提示文案「令牌明文只显示一次，请立即复制到客户端；关闭后无法再次查看」；关闭按钮清空 `created`。
  - 列表表格列：设备名、状态（`tokenState(expires_at, new Date())` → 正常/即将到期/已过期）、创建时间、到期时间、最后使用（时间 + IP/UA 悬停 title 或辅助文字）、操作（重新生成 → 确认后 `apiPost('desktop-tokens/'+id+'/rotate', {})` 并展示新明文；撤销 → 确认后 `apiDelete('desktop-tokens/'+id)` 并刷新）。
  - 空列表提示「尚未生成设备令牌。桌面客户端需要令牌才能连接」。
  - 文案全部走 `makeT(getLang())`，`i18n.ts` 补 `settings.desktop_tokens.*` 中英文。
- `Settings.tsx`：引入并渲染 `<DesktopTokens />`（组件内部处理 desktop 隐藏）。

- [ ] **Step 4: 运行测试通过**

Run: `cd web && npm test`
Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add web/src/components/DesktopTokens.tsx web/src/components/DesktopTokens.test.tsx web/src/pages/Settings.tsx web/src/i18n.ts web/src/index.css
git commit -m "feat(web): manage desktop device tokens from the settings page"
```

---

### Task 9: 桌面连接门、桌面设置卡片与更新入口

**Files:**
- Create: `web/src/components/DesktopGate.tsx`
- Create: `web/src/components/DesktopConnect.tsx`
- Test: `web/src/components/DesktopConnect.test.tsx`
- Modify: `web/src/App.tsx`（桌面模式交由 `DesktopGate` 包裹）、`web/src/pages/Settings.tsx`（桌面卡片；桌面模式隐藏备份导出/导入与缓存导出/导入）、`web/src/i18n.ts`、`web/src/index.css`

**Interfaces:**
- Consumes: Task 7 `desktopStatus/desktopConnect/desktopDisconnect/checkForUpdate/openUpdateDownload/isValidServerURL/normalizeServerURL/DESKTOP_AUTH_EVENT/ClientError/clientVersion`；现有 `AccountProvider`/`Shell`（`App.tsx` 内）；`apiGet('desktop-token/self')`。
- Produces: `DesktopGate` 默认导出；`DesktopConnect` 默认导出，props `{ initialServerURL?: string; notice?: string; onConnected: (r: ConnectResult) => void }`。

- [ ] **Step 1: 写失败测试**

`web/src/components/DesktopConnect.test.tsx`：

```tsx
import { renderToStaticMarkup } from 'react-dom/server'
import { beforeEach, describe, expect, test } from 'vitest'
import DesktopConnect from './DesktopConnect'
import { setLang } from '../i18n'

beforeEach(() => setLang('zh-CN'))

describe('DesktopConnect', () => {
  test('has server URL and password token fields and a connect button', () => {
    const html = renderToStaticMarkup(<DesktopConnect onConnected={() => undefined} initialServerURL="http://nas:8788" />)
    expect(html).toContain('http://nas:8788')
    expect(html).toContain('type="password"')
    expect(html).toContain('连接服务器')
    expect(html).toContain('令牌')
  })
  test('shows the reconnect notice when a token was revoked', () => {
    const html = renderToStaticMarkup(<DesktopConnect onConnected={() => undefined} notice="设备令牌已撤销，请在飞牛网页端重新生成" />)
    expect(html).toContain('设备令牌已撤销')
  })
})
```

- [ ] **Step 2: 运行测试确认失败**

Run: `cd web && npm test -- src/components/DesktopConnect.test.tsx`
Expected: FAIL（组件不存在）。

- [ ] **Step 3: 实现连接门与桌面设置卡片**

1. `DesktopConnect.tsx`：
   - 表单字段：服务器地址（默认 `initialServerURL` 或 `http://` 占位）、设备令牌（`type="password"`，`autoComplete="off"`）。
   - 提交校验：`isValidServerURL` 不通过 → 错误文案；提交调用 `desktopConnect(normalizeServerURL(serverURL), token.trim())`；成功后立即清空 `token` state 并 `onConnected(result)`；失败按 `ClientError.code` 用 `errorText(code, getLang())` 或 `error.message` 显示。
   - `notice` 显示在顶部（重连原因）。
   - 文案走 `makeT`，i18n 补 `desktop.connect.*`。
2. `DesktopGate.tsx`：
   - 非桌面模式不使用（`App.tsx` 判断）。
   - 状态：`status | null`、`reconnectNotice: string`、`loading`。
   - 挂载调用 `desktopStatus()`；订阅 `window` 的 `DESKTOP_AUTH_EVENT`：设置 `status = {...status, configured: false}` 并保存 `notice = errorText(detail.code)`；`status?.configured && !reconnectNotice` 时渲染 `<AccountProvider><Shell /></AccountProvider>`；否则 `<DesktopConnect initialServerURL={status?.server_url} notice={reconnectNotice} onConnected={...} />`；初始加载显示「正在连接…」。
3. `App.tsx`：把 `Shell` 与 `AccountProvider` 导出/保留在文件内；默认导出的 `App` 在 `isDesktop()` 时返回 `<DesktopGate />`，否则保持原 `<AccountProvider><Shell /></AccountProvider>`。注意避免循环依赖：`DesktopGate` 需要 `AccountProvider` 与 `Shell`——把 `AccountProvider` 从 `./AccountContext` 直接导入，`Shell` 从 `App.tsx` 导出或把 `DesktopGate` 的已连接渲染改为由 `App.tsx` 传入 `children`。**采用后者**：`<DesktopGate>{<AccountProvider><Shell /></AccountProvider>}</DesktopGate>`，`DesktopGate` props `{ children: ReactNode }`，避免 `DesktopGate` 反向导入 `App`。
4. `Settings.tsx`：
   - 桌面卡片（`isDesktop()` 时显示，置于 `about` 卡片前）：加载 `desktopStatus()` 显示服务器地址与客户端版本；加载 `apiGet('desktop-token/self')` 显示令牌名称/到期时间与 `tokenState` 提醒；按钮「检查更新」→ `checkForUpdate()` 展示 `up_to_date`/`available`（版本+说明+「打开下载页」调用 `openUpdateDownload()`）/`feed_not_configured`/其他 reason 文案；按钮「断开连接」→ `window.confirm` 后 `desktopDisconnect()` 并 `window.location.reload()`。
   - 备份卡片：`isDesktop()` 时隐藏导出/导入按钮与文件输入，保留说明「桌面客户端不操作本机文件，备份导出/导入请在飞牛网页端操作」。
   - 缓存卡片：`isDesktop()` 时隐藏「导出」「导入」按钮与文件输入，保留「管理」。
   - 更新文案 i18n 补 `desktop.settings.*`。

- [ ] **Step 4: 运行测试通过**

Run: `cd web && npm test`
Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add web/src/components/DesktopGate.tsx web/src/components/DesktopConnect.tsx web/src/components/DesktopConnect.test.tsx web/src/App.tsx web/src/pages/Settings.tsx web/src/i18n.ts web/src/index.css
git commit -m "feat(web): add desktop connect gate and desktop settings card"
```

---

### Task 10: 桌面功能边界：服务端路径浏览器与隐藏本机文件操作

**Files:**
- Create: `web/src/serverBrowser.ts`、`web/src/serverBrowser.test.ts`
- Create: `web/src/components/ServerBrowser.tsx`、`web/src/components/ServerBrowser.test.tsx`
- Modify: `web/src/pages/Files.tsx`、`web/src/pages/Settings.tsx`、`web/src/components/Player.tsx`、`web/src/components/ImageViewer.tsx`、`web/src/i18n.ts`

**Interfaces:**
- Consumes: `apiGet('fs/folders')`、`apiGet('fs/list?path=...')`、Task 7 `isDesktop`、`pickerMode`；现有上传队列调用 `POST uploads {local_paths, parent_id}` 与 `download_dir` 设置。
- Produces:
  ```ts
  // serverBrowser.ts
  export type FSItem = { name: string; is_dir: boolean; size: number; modified?: string }
  export function parentOf(path: string): string | null
  export function joinServerPath(dir: string, name: string): string
  export function sortBrowserEntries(items: FSItem[]): FSItem[]
  export function togglePicked(picked: string[], path: string): string[]
  ```

- [ ] **Step 1: 写失败测试**

`web/src/serverBrowser.test.ts`：

```ts
import { describe, expect, test } from 'vitest'
import { joinServerPath, parentOf, sortBrowserEntries, togglePicked } from './serverBrowser'

describe('server browser paths', () => {
  test('parent and join on unix server paths', () => {
    expect(parentOf('/vol1/movies')).toBe('/vol1')
    expect(parentOf('/vol1')).toBe('/')
    expect(parentOf('/')).toBeNull()
    expect(joinServerPath('/vol1/movies', 'a.mp4')).toBe('/vol1/movies/a.mp4')
    expect(joinServerPath('/', 'a.mp4')).toBe('/a.mp4')
  })
  test('directories first then case-insensitive name', () => {
    const sorted = sortBrowserEntries([
      { name: 'b.txt', is_dir: false, size: 1 },
      { name: 'A', is_dir: true, size: 0 },
      { name: 'a2', is_dir: false, size: 1 },
    ])
    expect(sorted.map((e) => e.name)).toEqual(['A', 'a2', 'b.txt'])
  })
  test('toggles picked files', () => {
    expect(togglePicked([], '/a')).toEqual(['/a'])
    expect(togglePicked(['/a'], '/a')).toEqual([])
    expect(togglePicked(['/a'], '/b')).toEqual(['/a', '/b'])
  })
})
```

`web/src/components/ServerBrowser.test.tsx`：

```tsx
import { renderToStaticMarkup } from 'react-dom/server'
import { beforeEach, describe, expect, test } from 'vitest'
import ServerBrowser from './ServerBrowser'
import { setLang } from '../i18n'

beforeEach(() => setLang('zh-CN'))

describe('ServerBrowser', () => {
  test('renders title and close control for both modes', () => {
    for (const mode of ['dir', 'files'] as const) {
      const html = renderToStaticMarkup(<ServerBrowser mode={mode} title="选择飞牛目录" onPick={() => undefined} onClose={() => undefined} />)
      expect(html).toContain('选择飞牛目录')
      expect(html).toContain('关闭')
    }
  })
})
```

- [ ] **Step 2: 运行测试确认失败**

Run: `cd web && npm test -- src/serverBrowser.test.ts src/components/ServerBrowser.test.tsx`
Expected: FAIL（模块不存在）。

- [ ] **Step 3: 实现浏览器与页面改造**

1. `serverBrowser.ts`：按测试实现纯函数；`parentOf`/`joinServerPath` 处理多条斜杠与根路径。
2. `ServerBrowser.tsx`：
   - 挂载加载 `apiGet<{items:{path:string; semantic_path?:string}[]}>('fs/folders')` 作为快捷根；点击根加载 `apiGet<{path:string; items:FSItem[]}>('fs/list?path='+encodeURIComponent(dir))`。
   - 顶部：标题、当前路径、上一级（`parentOf`）、关闭。
   - 列表：目录行点击进入；`mode='files'` 时文件行可多选（`togglePicked`），底部「上传所选 (n)」→ `onPick(selected)`；`mode='dir'` 时底部「选择此目录」→ `onPick([currentPath])`。
   - 错误：`ApiError` 显示 `error.message`（如 `fnos_unavailable` → 飞牛文件服务不可用）。
3. `Files.tsx`：把现有 `uploadFiles` 中「选择路径 + POST uploads」拆成 `queueUploads(paths: string[])`；`uploadFiles()` 改为：
   ```ts
   if (pickerMode(hostAvailable()) === 'server') { setUploadPickerOpen(true); return }
   // 原 fnos pickFiles / askPath 逻辑保持不变
   ```
   渲染 `<ServerBrowser mode="files" title={t('files.pick_upload_files')} ... />`，`onPick={(paths) => { setUploadPickerOpen(false); void queueUploads(paths) }}`。保持 `merged` 守卫不变。
4. `Settings.tsx`：`chooseDownloadDir()` 在 `pickerMode(hostAvailable()) === 'server'` 时打开 `<ServerBrowser mode="dir" ...>` 并在 `onPick` 中 `editUser('download_dir', paths[0])`；原 fnos/askPath 分支不变。
5. `Player.tsx`：本机下载 `<a download>` 仅在 `!isDesktop()` 时渲染。
6. `ImageViewer.tsx`：下载链接仅在 `!isDesktop()` 时渲染。
7. i18n 补 `serverBrowser.*` 中英文。

- [ ] **Step 4: 运行测试通过**

Run: `cd web && npm test`
Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add web/src/serverBrowser.ts web/src/serverBrowser.test.ts web/src/components/ServerBrowser.tsx web/src/components/ServerBrowser.test.tsx web/src/pages/Files.tsx web/src/pages/Settings.tsx web/src/components/Player.tsx web/src/components/ImageViewer.tsx web/src/i18n.ts
git commit -m "feat(web): replace host pickers with a server browser in desktop mode"
```

---

### Task 11: 桌面客户端模块、凭据存储与本地服务器（静态资源 + 连接端点）

**Files:**
- Create: `desktop/go.mod`、`desktop/go.sum`（`go mod tidy` 生成）
- Create: `desktop/internal/version/version.go`
- Create: `desktop/internal/webui/webui.go`、`desktop/internal/webui/dist/.keep`
- Create: `desktop/internal/credentials/store.go`、`desktop/internal/credentials/store_test.go`
- Create: `desktop/internal/localserver/serverurl.go`、`serverurl_test.go`
- Create: `desktop/internal/localserver/server.go`、`connect.go`、`static.go`
- Test: `desktop/internal/localserver/server_test.go`、`connect_test.go`、`static_test.go`
- Modify: `.gitignore`、`Makefile`（新增 `desktop-web` 目标）

**Interfaces:**
- Consumes: `fnos-pikpak/cscontract`（`replace fnos-pikpak => ..`）；`github.com/zalando/go-keyring`。
- Produces:
  ```go
  // desktop/internal/version
  var Version = "0.1.0"

  // desktop/internal/webui
  var FS embed.FS // //go:embed all:dist

  // desktop/internal/credentials
  var ErrNotConfigured, ErrNotFound error
  type SecretStore interface { Get(service, account string) (string, error); Set(service, account, secret string) error; Delete(service, account string) error }
  type KeyringStore struct{ Service string }
  func NewKeyringStore(service string) *KeyringStore
  type MemStore struct{ ... }
  func NewMemStore() *MemStore
  type Store struct{ ... }
  func NewStore(secrets SecretStore, configPath, service string) *Store
  func (s *Store) Load() (serverURL, token string, err error)
  func (s *Store) Save(serverURL, token string) error
  func (s *Store) Clear() error

  // desktop/internal/localserver
  type Options struct {
      Store         *credentials.Store
      Assets        fs.FS
      Version       string
      Now           func() time.Time
      HTTPClient    *http.Client
  }
  type Server struct{ ... }
  func Start(opts Options) (*Server, error)
  func (s *Server) URL() string   // http://127.0.0.1:<port><prefix>/
  func (s *Server) Prefix() string // /p/<32hex>/
  func (s *Server) Handler() http.Handler
  func (s *Server) Close() error
  func normalizeServerURL(raw string) (string, error)
  ```

- [ ] **Step 1: 初始化模块并写失败测试**

`desktop/go.mod`（先手写，`go mod tidy` 后由工具补依赖版本）：

```
module fnos-pikpak/desktop

go 1.27

require (
	fnos-pikpak v0.0.0
	github.com/zalando/go-keyring v0.2.6
)

replace fnos-pikpak => ..
```

`desktop/internal/credentials/store_test.go`：

```go
package credentials

import (
	"errors"
	"os"
	"testing"
)

func TestStoreSaveLoadClear(t *testing.T) {
	secrets := NewMemStore()
	path := t.TempDir() + "/PikPak/config.json"
	s := NewStore(secrets, path, "top.hypnos.pikpak")
	if _, _, err := s.Load(); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("empty load err=%v", err)
	}
	if err := s.Save("http://nas:8788", "pkdt_token"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("config mode err=%v info=%v", err, info)
	}
	url, token, err := s.Load()
	if err != nil || url != "http://nas:8788" || token != "pkdt_token" {
		t.Fatalf("load=%q %q err=%v", url, token, err)
	}
	if err := s.Clear(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Load(); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("after clear err=%v", err)
	}
}

func TestStoreSaveNewServerDropsOldEntry(t *testing.T) {
	secrets := NewMemStore()
	s := NewStore(secrets, t.TempDir()+"/config.json", "top.hypnos.pikpak")
	if err := s.Save("http://a:8788", "tok-a"); err != nil {
		t.Fatal(err)
	}
	if err := s.Save("http://b:8788", "tok-b"); err != nil {
		t.Fatal(err)
	}
	url, token, err := s.Load()
	if err != nil || url != "http://b:8788" || token != "tok-b" {
		t.Fatalf("load=%q %q err=%v", url, token, err)
	}
	if _, err := secrets.Get("top.hypnos.pikpak", "server:http://a:8788"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("old secret kept: err=%v", err)
	}
}

type failingStore struct{}

func (failingStore) Get(string, string) (string, error)      { return "", ErrNotFound }
func (failingStore) Set(string, string, string) error        { return errors.New("keychain locked") }
func (failingStore) Delete(string, string) error             { return nil }

func TestStoreSaveFailureKeepsOldProfile(t *testing.T) {
	secrets := NewMemStore()
	s := NewStore(secrets, t.TempDir()+"/config.json", "top.hypnos.pikpak")
	if err := s.Save("http://a:8788", "tok-a"); err != nil {
		t.Fatal(err)
	}
	s.secrets = failingStore{}
	if err := s.Save("http://b:8788", "tok-b"); err == nil {
		t.Fatal("expected keyring error")
	}
	s.secrets = secrets
	url, token, err := s.Load()
	if err != nil || url != "http://a:8788" || token != "tok-a" {
		t.Fatalf("old profile lost: %q %q %v", url, token, err)
	}
}
```

`desktop/internal/localserver/serverurl_test.go`：

```go
package localserver

import "testing"

func TestNormalizeServerURL(t *testing.T) {
	ok := map[string]string{
		"http://192.168.1.10:8788":            "http://192.168.1.10:8788",
		"https://pikpak.example.com/":         "https://pikpak.example.com",
		" http://nas:8788/pk/ ":               "http://nas:8788/pk",
		"https://nas.example.com/a/b":         "https://nas.example.com/a/b",
	}
	for in, want := range ok {
		got, err := normalizeServerURL(in)
		if err != nil || got != want {
			t.Fatalf("normalize(%q)=%q,%v want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "ftp://nas:8788", "http://u:p@nas:8788", "http://nas:8788?x=1", "http://nas:8788/#/files", "http://nas:8788/a/../b", "nas:8788"} {
		if _, err := normalizeServerURL(bad); err == nil {
			t.Fatalf("normalize(%q) should fail", bad)
		}
	}
}
```

`desktop/internal/localserver/server_test.go`（节选，使用 `testing/fstest.MapFS` 与 `httptest`）：

```go
package localserver

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"fnos-pikpak/desktop/internal/credentials"
)

func testAssets() fstest.MapFS {
	return fstest.MapFS{
		"index.html":    {Data: []byte("<html><head><title>PikPak</title></head><body><div id=\"root\"></div></body></html>")},
		"assets/app.js": {Data: []byte("console.log('pikpak')")},
	}
}

func startTestServer(t *testing.T, opts Options) *Server {
	t.Helper()
	if opts.Store == nil {
		opts.Store = credentials.NewStore(credentials.NewMemStore(), t.TempDir()+"/config.json", "top.hypnos.pikpak")
	}
	if opts.Assets == nil {
		opts.Assets = testAssets()
	}
	if opts.Version == "" {
		opts.Version = "2.8.0"
	}
	srv, err := Start(opts)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}

func TestLocalServerServesUIWithBootstrapAndPrefix(t *testing.T) {
	srv := startTestServer(t, Options{})
	res, err := http.Get(srv.URL())
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != 200 || !strings.Contains(string(body), "__PIKPAK_DESKTOP__") || !strings.Contains(string(body), "2.8.0") {
		t.Fatalf("status=%d body=%s", res.StatusCode, body)
	}
	// 前缀之外不可访问
	root := strings.TrimSuffix(srv.URL(), srv.Prefix())
	res2, _ := http.Get(root + "/p/not-this-prefix/api/me")
	defer res2.Body.Close()
	if res2.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign prefix status=%d", res2.StatusCode)
	}
}

func TestLocalServerRejectsForeignHostAndOrigin(t *testing.T) {
	srv := startTestServer(t, Options{})
	req, _ := http.NewRequest(http.MethodGet, srv.URL()+"__client/status", nil)
	req.Host = "evil.example"
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("foreign host status=%d", res.StatusCode)
	}
	req, _ = http.NewRequest(http.MethodPost, srv.URL()+"__client/disconnect", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://evil.example")
	res, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("foreign origin status=%d", res.StatusCode)
	}
}

func TestLocalServerStatusAndDisconnect(t *testing.T) {
	srv := startTestServer(t, Options{})
	get := func() map[string]any {
		res, err := http.Get(srv.URL() + "__client/status")
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(res.Body).Decode(&out)
		return out
	}
	if st := get(); st["configured"] != false || st["client_version"] != "2.8.0" {
		t.Fatalf("status=%v", st)
	}
}
```

`desktop/internal/localserver/connect_test.go`（核心用例，统一断言错误码）：

```go
func TestLocalServerConnectStoresProfileAfterProbingSelf(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/desktop-token/self" || r.Header.Get("Authorization") != "Bearer pkdt_good" || r.Header.Get("X-Client-Version") != "2.8.0" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":"invalid_token","message":"bad"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"t1","name":"MacBook","scope":"full","created_at":"2026-12-17T00:00:00Z","expires_at":"2027-03-17T00:00:00Z","api_version":1,"min_client_version":"2.8.0","server_version":"2.8.0"}`))
	}))
	defer upstream.Close()
	secrets := credentials.NewMemStore()
	store := credentials.NewStore(secrets, t.TempDir()+"/config.json", "top.hypnos.pikpak")
	srv := startTestServer(t, Options{Store: store})

	res := postJSON(t, srv.URL()+"__client/connect", map[string]any{"server_url": upstream.URL + "/", "token": "pkdt_good"})
	if res.status != http.StatusOK {
		t.Fatalf("connect status=%d body=%s", res.status, res.body)
	}
	if strings.Contains(res.body, "pkdt_good") {
		t.Fatalf("connect response leaked token: %s", res.body)
	}
	url, token, err := store.Load()
	if err != nil || url != upstream.URL || token != "pkdt_good" {
		t.Fatalf("stored=%q %q %v", url, token, err)
	}
	st := getStatus(t, srv)
	if st["configured"] != true || st["server_url"] != upstream.URL {
		t.Fatalf("status=%v", st)
	}
	// disconnect clears
	res = postJSON(t, srv.URL()+"__client/disconnect", map[string]any{})
	if res.status != http.StatusOK || getStatus(t, srv)["configured"] != false {
		t.Fatalf("disconnect status=%d status=%v", res.status, getStatus(t, srv))
	}
}

func TestLocalServerConnectMapsErrors(t *testing.T) {
	// 子用例分别让假上游返回：401 invalid_token/token_expired/token_revoked、
	// 404 → 426 server_too_old、200 缺 api_version → 426 server_too_old、
	// 200 api_version=2 → 426 client_too_old、200 min_client_version=9.0.0 → 426 client_too_old、
	// 426 client_too_old → 426 client_too_old、302 → 502 server_unreachable、连接拒绝 → 502 server_unreachable。
	// 每个子用例断言 HTTP 状态与 error.code。
}
```

（`postJSON`/`getStatus` 为测试文件内小辅助；`connect_test.go` 必须覆盖 `invalid_url` 400、`invalid_token/token_expired/token_revoked` 401、`server_too_old` 426、`client_too_old` 426、`server_unreachable` 502。）

`static_test.go`：`TestStaticSPAFallbackAndMissingAsset404`：请求 `assets/app.js` 200 且返回 JS；请求 `missing.js` 404；请求 `files` 返回注入后的 index；无 `__client` 静态泄露。

- [ ] **Step 2: 运行测试确认失败**

Run: `cd desktop && go test ./internal/...`
Expected: FAIL（包/函数未定义）。

- [ ] **Step 3: 实现凭据与本地服务器**

- `Makefile` 新增：
  ```make
  desktop-web: web
  	rm -rf desktop/internal/webui/dist/assets desktop/internal/webui/dist/index.html
  	cp -R internal/webdist/dist/. desktop/internal/webui/dist/
  ```
- `.gitignore` 追加：`desktop/internal/webui/dist/*`、`!desktop/internal/webui/dist/.keep`、`desktop/bin/`、`desktop/build/bin/`、`desktop/.cache/`。
- `credentials/store.go`：
  - `KeyringStore` 调 `keyring.Get/Set/Delete`，`ErrNotFound` 映射 `keyring.ErrNotFound` → `credentials.ErrNotFound`。
  - `MemStore` 线程安全 map，键 `service+"\x00"+account`。
  - 配置文件 JSON `{ "server_url": "..." }`；`Save`：`os.MkdirAll(dir, 0o700)`，先 `secrets.Set(service, "server:"+serverURL, token)`，再临时文件 + `Chmod(0600)` + rename 写 config；写 config 失败则尽力 `secrets.Delete` 新条目并返回错误；成功后若旧 config 的 URL 不同，尽力删除旧 secret。`Load`：读 config；无文件或 URL 空 → `ErrNotConfigured`；读 secret；`ErrNotFound` → `ErrNotConfigured`。`Clear`：读旧 config（若有）删除对应 secret（忽略 `ErrNotFound`），删除 config 文件（忽略不存在）。
- `localserver/serverurl.go`：`normalizeServerURL` 用 `net/url`，规则见测试；返回 scheme://host + 去尾斜杠 path。
- `localserver/server.go`：
  - `Start`：`net.Listen("tcp", "127.0.0.1:0")`；生成 16 字节 hex 前缀 `/p/<hex>/`；加载 profile（`Load` 成功则设 active，否则无）；构造 `http.Server{Handler: s.routes()}`（`ReadHeaderTimeout: 10s`）；goroutine Serve；`Close` 用 3 秒 Shutdown。
  - `routes()`：外层安全中间件（Host 只允许 `127.0.0.1:<port>`/`localhost:<port>`，Origin 若非空必须等于本机 origin，否则 403；设置 `X-Content-Type-Options: nosniff`、`Referrer-Policy: no-referrer`）；要求 `strings.HasPrefix(path, s.prefix)`，剥离前缀后路由：`/__client/status`（GET）、`/__client/connect`（POST）、`/__client/disconnect`（POST）、`/api/`（Task 12 代理占位：503 `not_connected`）、其余 `serveStatic`。
  - 并发安全 active 连接：`sync.RWMutex`，`activeConn{serverURL, token}`；`current()` 返回快照。
- `localserver/static.go`：`fs.Sub(opts.Assets, ".")` 直接使用 `fs.FS`（调用方传 dist 根）；`serveStatic` 按 spec 4.3；注入脚本用 `json.Marshal(s.version)` 生成安全字符串，插在 `<head>` 后（无 `<head>` 则前置）。
- `localserver/connect.go`：
  - `POST __client/connect`：`requireJSON`（Content-Type application/json）；解码 `{server_url, token}` 限 8KB；`normalizeServerURL` 失败 → 400 `invalid_url`；空 token → 400 `invalid_token`？用 400 `bad_request`（契约补 `bad_request` 常量；或复用 `invalid_url` 不合适——在 `cscontract` 增加 `CodeBadRequest = "bad_request"` 并在 Task 1 同步）。
  - 探测：`probeSelf(ctx, baseURL, token, version)` 用 `s.httpClient`（默认 10 秒超时、`CheckRedirect` 返回 `http.ErrUseLastResponse`）；请求 `{base}/api/desktop-token/self`；按 spec 4.3 映射状态：200 解析并校验 `api_version == cscontract.APIVersion`（大于 → `client_too_old`；小于/缺失 → `server_too_old`）、`min_client_version`（`VersionAtLeast(version, min)` 为 false → `client_too_old`）；401 透传 `error.code`（缺省 `invalid_token`）；404 → `server_too_old`；426 解析并透传 `client_too_old`；3xx → `server_unreachable`；其他 → `upstream_error`；网络错误 → `server_unreachable`。
  - 成功后 `store.Save(baseURL, token)`（失败 → 500 `internal`，不泄漏 token），更新 active；响应 `{server_url, server_version, api_version, token:{id,name,scope,created_at,expires_at}}`。
  - `disconnect`：`store.Clear()` + 清 active；返回 `{ok:true}`。
  - 错误体统一 `{"error":{"code":"...","message":"..."}}`，消息为中文，不含 token。

- [ ] **Step 4: 运行测试通过**

Run: `cd desktop && go mod tidy && go test ./internal/...`
Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add .gitignore Makefile desktop/go.mod desktop/go.sum desktop/internal/version desktop/internal/webui desktop/internal/credentials desktop/internal/localserver
git commit -m "feat(desktop): add credentials store and local server with connect flow"
```

---

### Task 12: 本地反向代理与 Range/流式转发（关键验证 #2 客户端）

**Files:**
- Create: `desktop/internal/localserver/proxy.go`
- Test: `desktop/internal/localserver/proxy_test.go`
- Modify: `desktop/internal/localserver/server.go`（`/api/` 路由改为 `s.proxyHandler()`）

**Interfaces:**
- Consumes: Task 11 `Server.current()`、`activeConn`、`Options.HTTPClient`（若未提供用默认 transport）。
- Produces: `func (s *Server) proxyHandler() http.Handler`；上游收到的请求带 `Authorization: Bearer <token>` 与 `X-Client-Version: <version>`。

- [ ] **Step 1: 写失败测试**

`desktop/internal/localserver/proxy_test.go`：

```go
package localserver

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"fnos-pikpak/desktop/internal/credentials"
)

func startConnectedServer(t *testing.T, upstream string, token string) *Server {
	t.Helper()
	secrets := credentials.NewMemStore()
	store := credentials.NewStore(secrets, t.TempDir()+"/config.json", "top.hypnos.pikpak")
	if err := store.Save(upstream, token); err != nil {
		t.Fatal(err)
	}
	return startTestServer(t, Options{Store: store})
}

func TestProxyInjectsBearerAndStripsSpoofedHeaders(t *testing.T) {
	var gotAuth, gotCookie, gotTrim, gotVersion, gotPath, gotQuery string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotCookie = r.Header.Get("Cookie")
		gotTrim = r.Header.Get("X-Trim-Userid")
		gotVersion = r.Header.Get("X-Client-Version")
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()
	srv := startConnectedServer(t, upstream.URL, "pkdt_real")

	req, _ := http.NewRequest(http.MethodGet, srv.URL()+"api/files?account=a1", nil)
	req.Header.Set("Authorization", "Bearer evil")
	req.Header.Set("Cookie", "sid=1")
	req.Header.Set("X-Trim-Userid", "1000")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("status=%d", res.StatusCode)
	}
	if gotAuth != "Bearer pkdt_real" || gotCookie != "" || gotTrim != "" || gotVersion != "2.8.0" {
		t.Fatalf("auth=%q cookie=%q trim=%q version=%q", gotAuth, gotCookie, gotTrim, gotVersion)
	}
	if gotPath != "/api/files" || gotQuery != "account=a1" {
		t.Fatalf("path=%q query=%q", gotPath, gotQuery)
	}
}

func TestProxyPreservesUpstreamBasePath(t *testing.T) {
	var gotPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_, _ = w.Write([]byte(`{}`))
	}))
	defer upstream.Close()
	srv := startConnectedServer(t, upstream.URL+"/pk", "tok")
	res, err := http.Get(srv.URL() + "api/health")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if gotPath != "/pk/api/health" {
		t.Fatalf("path=%q", gotPath)
	}
}

func TestProxyRangeAndStreaming(t *testing.T) {
	body := bytes.Repeat([]byte("0123456789"), 1024)
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/stream/f1" {
			http.ServeContent(w, r, "a.mp4", time.Unix(1_700_000_000, 0), bytes.NewReader(body))
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "first-chunk")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-release
		_, _ = io.WriteString(w, "last-chunk")
	}))
	defer upstream.Close()
	srv := startConnectedServer(t, upstream.URL, "tok")

	// Range 206 原样转发
	req, _ := http.NewRequest(http.MethodGet, srv.URL()+"api/stream/f1", nil)
	req.Header.Set("Range", "bytes=0-99")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusPartialContent || res.Header.Get("Content-Range") != "bytes 0-99/10240" || len(got) != 100 {
		t.Fatalf("status=%d range=%q len=%d", res.StatusCode, res.Header.Get("Content-Range"), len(got))
	}

	// 流式：上游未结束前客户端已读到首块
	res2, err := http.Get(srv.URL() + "api/events")
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, len("first-chunk"))
	done := make(chan error, 1)
	go func() { _, err := io.ReadFull(res2.Body, buf); done <- err }()
	select {
	case err := <-done:
		if err != nil || string(buf) != "first-chunk" {
			t.Fatalf("stream first chunk=%q err=%v", buf, err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("proxy buffered the stream")
	}
	close(release)
	rest, _ := io.ReadAll(res2.Body)
	res2.Body.Close()
	if !strings.HasSuffix(string(rest), "last-chunk") {
		t.Fatalf("rest=%q", rest)
	}
}

func TestProxyNotConnectedAndUpstreamDown(t *testing.T) {
	srv := startTestServer(t, Options{})
	res, err := http.Get(srv.URL() + "api/me")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("not connected status=%d", res.StatusCode)
	}
}
```

（`proxy_test.go` 另补：上游 401 错误体透传；上游关闭端口 → 502 `server_unreachable` 且响应不含 token；请求保留 `?t=` stream token 查询串。）

- [ ] **Step 2: 运行测试确认失败**

Run: `cd desktop && go test ./internal/localserver -run TestProxy -v`
Expected: FAIL（代理未实现）。

- [ ] **Step 3: 实现代理**

`proxy.go` 按 spec 4.4：
- `Rewrite`：用 `s.current()` 快照解析 `serverURL`；`pr.SetURL(target)` 后设置 `pr.Out.URL.Path = joinURLPath(target.Path, reqPath)`（`reqPath` 为剥离前缀后的 `/api/...` 路径）；`RawQuery` 保留；`Host = target.Host`；删除入站 `Authorization`、`Cookie`、`Origin`、`Referer` 及前缀为 `X-Trim-`（大小写不敏感）的头；设置 `Authorization`、`X-Client-Version`；`SetXForwarded()` 可省略。
- `Transport`：默认 `&http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext, ResponseHeaderTimeout: 30 * time.Second, TLSHandshakeTimeout: 10 * time.Second, IdleConnTimeout: 90 * time.Second, DisableCompression: true}`；`FlushInterval: -1`。
- `ErrorHandler`：`slog.Warn("desktop proxy error", "method", r.Method, "path", r.URL.Path, "err", err)`（不记录 query），写 502 `server_unreachable` JSON。
- 未连接写 503 `not_connected`。

- [ ] **Step 4: 运行测试通过**

Run: `cd desktop && go test ./internal/...`
Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add desktop/internal/localserver/proxy.go desktop/internal/localserver/proxy_test.go desktop/internal/localserver/server.go
git commit -m "feat(desktop): proxy API and video ranges with injected bearer token"
```

---

### Task 13: Wails v3 桌面壳、打包配置与双平台关键验证（关键验证 #2/#3 真机）

**Files:**
- Create: `desktop/main.go`
- Create: `desktop/build/config.yml`（Wails v3 应用元数据：名称 `PikPak`、Bundle ID `top.hypnos.pikpak`、macOS 最低 13.0）
- Create: `desktop/build/darwin/Info.plist` 或由 Wails 模板生成的等价配置（包含 `NSAppTransportSecurity` → `NSAllowsLocalNetworking = true`、`LSMinimumSystemVersion = 13.0`、`CFBundleIdentifier = top.hypnos.pikpak`）
- Create: `desktop/build/appicon.png`（从 `assets/icon-source.png` 复制）
- Create: `desktop/README.md`（构建与真机验证命令）
- Modify: `Makefile`（新增 `desktop-build` 目标）、`.gitignore`
- Test: 真机验证报告 `docs/cs-spike-report.md`（记录验证结果与 Wails v3 实际 API 选择）

**Interfaces:**
- Consumes: Task 11/12 `localserver.Start`、`credentials`、`webui.FS`、`version.Version`；Task 14 可后补，先以无更新配置启动（`UpdateFeedURL` 为空）。
- Produces: 可运行 macOS/Windows 桌面二进制；`--version` 打印版本；窗口加载 `srv.URL()`。

- [ ] **Step 1: 写 Wails 入口与构建配置**

`desktop/main.go`：
- `flag.Bool("version", false)`，在创建 Wails 应用前打印 `version.Version` 并退出。
- 配置路径：`os.UserConfigDir()` → `<dir>/PikPak/config.json`；`credentials.NewStore(credentials.NewKeyringStore(cscontract.ServiceName), path, cscontract.ServiceName)`。
- `localserver.Start(localserver.Options{Store: store, Assets: webui.FS, Version: version.Version})`；失败 `log.Fatal`。
- Wails v3（按 v3.1 包 API，以 `go doc` 为准）：
  - `application.New(application.Options{Name: "PikPak", Version: version.Version, Assets: application.AssetOptions{Handler: srv.Handler()}, Mac: application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: true}})`。
  - 创建主窗口：`Title: "PikPak"`、`Width: 1280`、`Height: 820`、`MinWidth: 960`、`MinHeight: 600`、初始 URL = `srv.URL()`。
  - `app.OnShutdown(func() { _ = srv.Close() })`，`app.Run()` 返回错误时 `log.Fatal`。
  - **兼容处理**：若 v3.1 窗口选项不接受外部 URL，则改为通过 `Assets.Options.Handler` 挂载 `srv.Handler()`，并把窗口初始路径设为 `srv.Prefix()`；无论哪种方式，必须满足 `window.location.pathname` 为 `/p/<prefix>/`（或 `/p/<prefix>/index.html`）。将实际采用的方式与版本写入 `docs/cs-spike-report.md`。
- 构建配置：应用名 `PikPak`、Bundle ID `top.hypnos.pikpak`、版本由 ldflags `-X fnos-pikpak/desktop/internal/version.Version=<version>` 及 Wails 配置注入；macOS 最低 13.0；macOS 窗口允许本地网络（ATS `NSAllowsLocalNetworking`）；图标来自 `assets/icon-source.png`。
- `Makefile` 增加：
  ```make
  WAILS ?= wails3
  desktop-build: desktop-web
  	cd desktop && $(WAILS) build
  ```

- [ ] **Step 2: 在 macOS 与 Windows 上执行关键验证并记录**

按顺序执行（两平台都做；若当前环境缺某平台真机，先完成可构建平台并把另一平台标为阻塞交 Athena 安排，不得跳过）：

1. 安装固定版本 Wails v3 CLI，`make desktop-web`，`cd desktop && go build ./internal/...` 单测通过；构建未签名应用。
2. macOS：`lipo -archs` 确认 universal（x86_64 + arm64）；`defaults read`/`PlistBuddy` 确认 Bundle ID `top.hypnos.pikpak`、版本号、最低系统 13.0；`PikPak.app/Contents/MacOS/PikPak --version` 输出目标版本。ad-hoc 签名 `codesign --force --deep --sign - PikPak.app` 并 `codesign --verify --deep --strict` 通过。
3. Windows：确认产物为 x64 PE，`go version -m PikPak.exe` 含 `GOARCH=amd64` 与注入版本；`--version`（若 GUI 子系统不输出，以 build info 为准）。
4. 启动应用：首次显示连接界面（不是空窗口/白屏）；确认页面 URL 路径为 `/p/<32hex>/`。
5. 连接一个满足 Task 5/6 的服务端（可用测试机或本机 `make dev` 方式启动的 CS 入口 + 测试 token）：连接成功进入文件页；浏览文件；打开视频并拖动进度条多次；服务端日志/代理观察可见 Range 请求（206）且带 `Authorization`，视频继续播放。
6. 检查 token 不泄露：WebView 的 `localStorage`/`sessionStorage` 无 token；`__client/status` 响应无 token；应用日志无 token。
7. 未签名启动体验：macOS Gatekeeper 拦截与绕过步骤、Windows SmartScreen 提示；记录到 `docs/desktop-client.md` 草稿或 `docs/cs-spike-report.md`。
8. 把结果（通过/失败、Wails API 方式、平台版本、遗留问题）写入 `docs/cs-spike-report.md`。

- [ ] **Step 3: 提交**

```bash
git add desktop/main.go desktop/build desktop/README.md Makefile .gitignore docs/cs-spike-report.md
git commit -m "feat(desktop): add Wails v3 shell and verify local proxy playback on macOS and Windows"
```

---

### Task 14: 手动更新检查与 Ed25519 签名清单

**Files:**
- Create: `desktop/internal/update/update.go`、`desktop/internal/update/update_test.go`
- Create: `desktop/tools/signmanifest/main.go`
- Modify: `desktop/internal/localserver/server.go`（Options 增加 `UpdateFeedURL`、`UpdatePublicKeyHex`、`Opener`；启动时解析公钥）、新增 `desktop/internal/localserver/update.go` 与 `update_test.go`
- Modify: `desktop/main.go`（ldflags 变量传入 Options；`Opener` 用系统浏览器打开）

**Interfaces:**
- Consumes: `cscontract.CompareVersions`；`localserver` 现有路由/安全中间件。
- Produces:
  ```go
  // desktop/internal/update
  var FeedURL string        // ldflag: -X fnos-pikpak/desktop/internal/update.FeedURL=...
  var PublicKeyHex string   // ldflag: -X fnos-pikpak/desktop/internal/update.PublicKeyHex=<64 hex>
  type Manifest struct { Version, PublishedAt, Notes string; Downloads map[string]string }
  type Result struct { Available bool `json:"available"`; Current string `json:"current"`; Latest string `json:"latest,omitempty"`; Notes string `json:"notes,omitempty"`; DownloadURL string `json:"download_url,omitempty"`; Reason string `json:"reason,omitempty"` }
  func AssetKey(goos, goarch string) string
  func ParsePublicKey(hexKey string) (ed25519.PublicKey, error)
  func ParseSeed(hexSeed string) ([]byte, error)
  func Sign(seed, manifest []byte) ([]byte, error)
  func Verify(publicKey ed25519.PublicKey, manifest, signature []byte) (Manifest, error)
  func Check(ctx context.Context, client *http.Client, feedURL string, publicKey ed25519.PublicKey, platformKey, current string) Result

  // localserver endpoints
  // POST __client/update/check -> update.Result
  // POST __client/open-update  -> opens the last verified download_url via Options.Opener
  ```

- [ ] **Step 1: 写失败测试**

`desktop/internal/update/update_test.go`：

```go
package update

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func testKey(t *testing.T) (ed25519.PublicKey, []byte) {
	t.Helper()
	seed := make([]byte, ed25519.SeedSize)
	for i := range seed {
		seed[i] = byte(i + 1)
	}
	priv := ed25519.NewKeyFromSeed(seed)
	return priv.Public().(ed25519.PublicKey), seed
}

func TestSignVerifyAndTamper(t *testing.T) {
	pub, seed := testKey(t)
	manifest := []byte(`{"version":"2.9.0","published_at":"2026-12-20T00:00:00Z","notes":"fix","downloads":{"darwin-universal":"https://github.com/o/r/releases/download/v2.9.0/a.dmg","windows-x64":"https://github.com/o/r/releases/download/v2.9.0/a.zip"}}`)
	sig, err := Sign(seed, manifest)
	if err != nil || len(sig) != ed25519.SignatureSize {
		t.Fatalf("sig len=%d err=%v", len(sig), err)
	}
	m, err := Verify(pub, manifest, sig)
	if err != nil || m.Version != "2.9.0" {
		t.Fatalf("manifest=%+v err=%v", m, err)
	}
	tampered := append([]byte(nil), manifest...)
	tampered[len(tampered)-1] = ' '
	if _, err := Verify(pub, tampered, sig); err == nil {
		t.Fatal("tampered manifest accepted")
	}
	// 错误公钥也失败
	otherPub := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize)).Public().(ed25519.PublicKey)
	if _, err := Verify(otherPub, manifest, sig); err == nil {
		t.Fatal("wrong key accepted")
	}
}

func TestParseKeysAndAssetKey(t *testing.T) {
	pub, seed := testKey(t)
	if got, err := ParsePublicKey(hex.EncodeToString(pub)); err != nil || !got.Equal(pub) {
		t.Fatalf("ParsePublicKey err=%v", err)
	}
	if _, err := ParsePublicKey("zz"); err == nil {
		t.Fatal("bad public key accepted")
	}
	if got, err := ParseSeed(hex.EncodeToString(seed)); err != nil || string(got) != string(seed) {
		t.Fatalf("ParseSeed err=%v", err)
	}
	if AssetKey("darwin", "arm64") != "darwin-universal" || AssetKey("darwin", "amd64") != "darwin-universal" {
		t.Fatal("darwin mapping")
	}
	if AssetKey("windows", "amd64") != "windows-x64" || AssetKey("linux", "amd64") != "" {
		t.Fatal("windows/linux mapping")
	}
}

func TestCheckPlatformFlow(t *testing.T) {
	pub, seed := testKey(t)
	manifest := []byte(`{"version":"2.9.0","published_at":"2026-12-20T00:00:00Z","notes":"n","downloads":{"darwin-universal":"https://example.com/PikPak.dmg","windows-x64":"https://example.com/PikPak.zip"}}`)
	sig, _ := Sign(seed, manifest)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest.json":
			_, _ = w.Write(manifest)
		case "/latest.json.sig":
			_, _ = w.Write([]byte(base64.StdEncoding.EncodeToString(sig)))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client := srv.Client()

	if got := Check(ctx, client, "", pub, "darwin-universal", "2.8.0"); got.Available || got.Reason != "feed_not_configured" {
		t.Fatalf("empty feed=%+v", got)
	}
	if got := Check(ctx, client, srv.URL+"/latest.json", pub, "darwin-universal", "2.8.0"); !got.Available || got.Latest != "2.9.0" || got.DownloadURL == "" {
		t.Fatalf("available=%+v", got)
	}
	if got := Check(ctx, client, srv.URL+"/latest.json", pub, "darwin-universal", "2.9.0"); got.Available || got.Reason != "up_to_date" {
		t.Fatalf("up_to_date=%+v", got)
	}
	if got := Check(ctx, client, srv.URL+"/latest.json", pub, "linux-amd64", "2.8.0"); got.Available || got.Reason != "no_asset" {
		t.Fatalf("no_asset=%+v", got)
	}
	badPub := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize)).Public().(ed25519.PublicKey)
	if got := Check(ctx, client, srv.URL+"/latest.json", badPub, "darwin-universal", "2.8.0"); got.Available || got.Reason != "invalid_signature" {
		t.Fatalf("invalid_signature=%+v", got)
	}
	if got := Check(ctx, client, "http://127.0.0.1:1/latest.json", pub, "darwin-universal", "2.8.0"); got.Available || got.Reason != "unreachable" {
		t.Fatalf("unreachable=%+v", got)
	}
}
```

`desktop/internal/localserver/update_test.go`：
- `TestLocalServerUpdateNotConfigured`：POST `__client/update/check` → `{available:false, reason:"feed_not_configured"}`；POST `__client/open-update` → 400（尚无已验证 URL）。
- `TestLocalServerUpdateVerifiedAndOpenOnlyVerifiedURL`：用 httptest 提供签名 manifest + `.sig`，Options 注入 `UpdateFeedURL`、`UpdatePublicKeyHex`、`Opener` 记录 URL、`ClientVersion`/`Version` 设为 2.8.0、平台通过 Options 固定 `PlatformKey`（测试注入，生产由 `runtime.GOOS/GOARCH` 推导，增加 `PlatformKey string` 可选字段）；check 返回 `available:true`；`open-update` 调用 opener 且参数为 manifest 中的 URL；请求体携带任意 `url` 被忽略（不使用请求提供的地址）。

- [ ] **Step 2: 运行测试确认失败**

Run: `cd desktop && go test ./internal/update ./internal/localserver -run 'TestSignVerify|TestParseKeys|TestCheckPlatform|TestLocalServerUpdate' -v`
Expected: FAIL（函数未定义）。

- [ ] **Step 3: 实现更新检查与签名工具**

- `update/update.go`：
  - `Fetch` 上限：manifest 64KB，签名 4KB；`http.Client` 由调用方提供（localserver 用 10 秒超时 client）；请求 `feedURL` 与 `feedURL+".sig"`。
  - `.sig` 内容为 base64（StdEncoding，忽略首尾空白）解码后做 Ed25519 验签；失败 → `invalid_signature`。
  - 校验版本合法；`CompareVersions(m.Version, current) <= 0` → `up_to_date`。
  - 资产选择 `AssetKey(runtime.GOOS, runtime.GOARCH)`（可在 Check 调用处传入 `platformKey`，本地端点用 `assetKeyFor(runtime.GOOS, runtime.GOARCH)` 或 Options.PlatformKey）；下载 URL 必须为 `https`；缺失 → `no_asset`。
  - 任何网络/HTTP 错误 → `unreachable`；结果始终带 `current`。
- `desktop/tools/signmanifest/main.go`：flags `-in`、`-out`；从环境变量 `UPDATE_SIGNING_KEY` 读 hex 种子（`ParseSeed`）；读入 manifest 原始字节，`Sign`，输出 base64 到 `-out`（0644）。失败 `log.Fatal`。
- `localserver/update.go`：
  - `Options` 增加 `UpdateFeedURL string`、`UpdatePublicKeyHex string`、`Opener func(string) error`、`PlatformKey string`。`Start` 解析公钥（为空则视为未配置，不报错）；保存 `lastUpdateURL`（互斥）。
  - `POST __client/update/check`：`requireJSON`；feed URL 取 `opts.UpdateFeedURL`，若空则 `update.FeedURL`；公钥取 `opts.UpdatePublicKeyHex`，若空则 `update.PublicKeyHex`；用 10 秒超时 client 调 `update.Check`；`Available && DownloadURL != ""` 时记录 `lastUpdateURL = DownloadURL`（覆盖旧值，否则清空）；返回 Result。
  - `POST __client/open-update`：`requireJSON`；`lastUpdateURL == ""` → 409 `no_update`（契约补 `CodeNoUpdate = "no_update"` 到 Task 1 常量）；`Opener == nil` → 503 `not_configured`；否则调用 `Opener(lastUpdateURL)`，失败 → 502 `upstream_error`；返回 `{ok:true}`。
- `desktop/main.go`：增加 ldflag 可注入变量或直接引用 `update.FeedURL`/`update.PublicKeyHex`，传给 `localserver.Options`；`Opener` 用 Wails/browser 或平台命令（darwin `open <url>`、windows `rundll32 url.dll,FileProtocolHandler <url>`）；仅打开经过验证的 URL。

- [ ] **Step 4: 运行测试通过**

Run: `cd desktop && go test ./internal/...`
Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add desktop/internal/update desktop/tools/signmanifest desktop/internal/localserver/update.go desktop/internal/localserver/update_test.go desktop/internal/localserver/server.go desktop/main.go cscontract/contract.go
git commit -m "feat(desktop): add signed manual update check and manifest signer"
```

---

### Task 15: GitHub workflow 桌面端打包与发布

**Files:**
- Create: `.github/workflows/build-desktop.yml`
- Modify: `Makefile`（若需补充 `desktop-test` 等，可保持 workflow 直接调用命令）
- 验证：GitHub Actions `workflow_dispatch` 运行与产物检查

**Interfaces:**
- Consumes: Task 11–14 的 `make desktop-web`、`desktop/` 模块、`desktop/tools/signmanifest`；`build-fpk.yml` 的 tag 触发约定。
- Produces: Release 资产 `PikPak-<version>-macOS-universal.dmg`、`PikPak-<version>-Windows-x64.zip`、`SHA256SUMS`、`SBOM.spdx.json`、按需 `latest.json` + `latest.json.sig`；Actions artifacts。

- [ ] **Step 1: 编写 workflow**

`.github/workflows/build-desktop.yml` 要点（完整 YAML 按此实现）：
- 触发：
  ```yaml
  on:
    push:
      tags: ['[0-9]*', 'v[0-9]*']
    workflow_dispatch:
      inputs:
        version:
          description: 'Version (x.y.z) for manual build'
          required: true
  ```
- 顶层 `permissions: { contents: read }`；`env: WAILS_VERSION: '3.1.0'`（实现时用 `go list -m -versions github.com/wailsapp/wails/v3` 与 Wails 文档确认 CLI 模块路径/版本并固定）。
- 每个 job 第一步解析版本：tag 事件取 `${GITHUB_REF_NAME#v}`，`workflow_dispatch` 取 `inputs.version`，用与 `build-fpk.yml` 相同正则 `^[0-9]+\.[0-9]+\.[0-9]+(-[0-9]+)?$` 校验；输出 `steps.version.outputs.version`。
- Job `test`（ubuntu-latest）：checkout、setup-go（`go-version-file: go.mod`）、setup-node（node 22，缓存 `web/package-lock.json`）；`make web`；`cd web && npm test`；`go test ./...`；`cd desktop && go test ./internal/...`。
- Job `desktop-macos`（macos-14）：
  - checkout、setup-go（`cache-dependency-path: go.sum` 可另加 `desktop/go.sum`）、setup-node；`make desktop-web`；
  - `go install github.com/wailsapp/wails/v3/cmd/wails3@v${{ env.WAILS_VERSION }}`（如路径不同按实际调整并写进 `desktop/README.md`）；
  - 构建（`wails3 build` 或项目 Task 配置），注入 `-X fnos-pikpak/desktop/internal/version.Version=$VERSION` 与更新配置 `-X .../update.FeedURL=https://github.com/${{ github.repository }}/releases/latest/download/latest.json`（公钥仅在配置 secret 时注入 hex）；
  - 打包：整理 `PikPak.app` 到临时目录（含 `Applications` 符号链接），`codesign --force --deep --sign - PikPak.app`，`codesign --verify --deep --strict PikPak.app`；校验 `lipo -archs` 含 `x86_64` 与 `arm64`；校验 Info.plist `CFBundleIdentifier=top.hypnos.pikpak`、`CFBundleShortVersionString=$VERSION`、`LSMinimumSystemVersion=13.0`；校验 `PikPak.app/Contents/MacOS/PikPak --version == $VERSION`；`hdiutil create -volname "PikPak" -srcfolder <stage> -ov -format UDZO dist/PikPak-${VERSION}-macOS-universal.dmg`；
  - `actions/upload-artifact@v4` 上传 `dist/PikPak-${VERSION}-macOS-universal.dmg`（`if-no-files-found: error`）。
- Job `desktop-windows`（windows-latest）：
  - 同上准备 Go/Node/Wails CLI 与 `make desktop-web`；
  - 构建 Windows amd64（`GOOS=windows GOARCH=amd64`，Wails v3 打包 `PikPak.exe`），注入版本与更新变量；
  - 验证：用 `go version -m PikPak.exe` 断言包含 `GOARCH=amd64` 和 `internal/version.Version=$VERSION`（若 `--version` 在有控制台时可用也可同时校验）；
  - 打包：`Compress-Archive` 生成 `dist/PikPak-${VERSION}-Windows-x64.zip`，内含 `PikPak.exe` 与未签名提示 `README.txt`；
  - 上传 artifact。
- Job `release`（`needs: [desktop-macos, desktop-windows]`，`if: startsWith(github.ref, 'refs/tags/')`，`runs-on: ubuntu-latest`，`environment: release`，`permissions: { contents: write }`）：
  - checkout（取 `desktop/tools/signmanifest` 与 git 版本）、`actions/download-artifact@v4`（`path: dist`、`merge-multiple: true`）；
  - 生成 `dist/SHA256SUMS`（`cd dist && sha256sum PikPak-* > SHA256SUMS`）；
  - SBOM：`anchore/sbom-action@v0`（`path: .`、`format: spdx-json`、`output-file: dist/SBOM.spdx.json`、`upload-artifact: false`、`upload-release-assets: false`）；
  - 更新 manifest（仅当 `secrets.DESKTOP_UPDATE_ED25519_KEY != ''`；通过 env 暴露存在性）：
    - 生成 `dist/latest.json`：`version`、`published_at`（UTC RFC3339）、`notes`（取 `git log -1 --pretty=%s`）、`downloads` 绝对 URL `https://github.com/${{ github.repository }}/releases/download/${{ github.ref_name }}/PikPak-${VERSION}-macOS-universal.dmg` 与 `...Windows-x64.zip`；
    - `UPDATE_SIGNING_KEY` 传给 `cd desktop && go run ./tools/signmanifest -in ../dist/latest.json -out ../dist/latest.json.sig`；
    - 未配置时 `echo "::warning::未配置 DESKTOP_UPDATE_ED25519_KEY：跳过 latest.json 签名清单。"`；
  - 发布：`GH_TOKEN: ${{ github.token }}`；`gh release view "$TAG" >/dev/null 2>&1 || gh release create "$TAG" --title "PikPak $VERSION" --generate-notes`；`gh release upload "$TAG" dist/* --clobber`；不覆盖 `build-fpk.yml` 写入的发布说明。
- 未签名提示：workflow 里不出现伪造的签名成功日志；`release` 上传的 `README.txt`/文档说明未签名。

- [ ] **Step 2: 本地静态检查 workflow**

Run: `python3 - <<'PY' ...` 解析 YAML（或用 `ruby -ryaml -e` / `python3 -c "import yaml"`，若无 yaml 用 `npx yaml-lint`）；检查 `desktop-web` 目标与 `go test ./internal/...` 本地可跑。
Expected: YAML 合法；`make desktop-web` 成功把 `internal/webdist/dist` 复制到 `desktop/internal/webui/dist`。

- [ ] **Step 3: 运行 workflow 验证产物**

通过 `gh workflow run build-desktop.yml -f version=2.8.0 --ref <当前分支>`（或 push 测试 tag 到非保护引用）运行，等待一次完整运行：

Run: `gh run watch <run-id>`（这是验收要求的一次前台等待）
Expected: `test`、`desktop-macos`、`desktop-windows` 全绿；artifacts 包含 DMG 与 zip，版本与 `2.8.0` 一致；若配置了更新密钥，`latest.json.sig` 可被 `update.Verify` 验证。记录 run 链接与产物大小到 `docs/cs-spike-report.md`。

- [ ] **Step 4: 提交**

```bash
git add .github/workflows/build-desktop.yml Makefile docs/cs-spike-report.md
git commit -m "ci: build and publish macOS and Windows desktop packages"
```

---

### Task 16: 文档、版本 2.8.0 与端到端验收清单

**Files:**
- Create: `docs/desktop-client.md`
- Create: `docs/cs-acceptance.md`
- Modify: `README.md`、`docs/install.md`
- Modify: `Makefile`（`VERSION ?= 2.8.0`）、`manifest`（`version=2.8.0`）
- 检查：`cscontract.MinClientVersion` 与版本一致（已是 `2.8.0`）

**Interfaces:**
- Consumes: 全部前序任务；`docs/cs-spike-report.md`。
- Produces: 面向用户/运维/测试的文档与发布说明。

- [ ] **Step 1: 编写用户与运维文档**

`docs/desktop-client.md` 至少包含：
- 服务端启用：默认 `:8788`、`--cs-listen`、`PIKPAK_CS_LISTEN`、`off` 禁用、日志 `cs listening on ...`、端口不可用时的 fail-soft 行为；原飞牛网页入口不变。
- 反向代理 HTTPS 示例（Nginx/Caddy）：`proxy_pass http://127.0.0.1:8788`、保留 `Range`、关闭响应缓冲（`proxy_buffering off`）避免拖动卡顿、`X-Forwarded-For` 透传（说明当前 last_used_ip 默认记录直连地址）；客户端填 `https://` 地址。
- Token 管理：网页「设置 → 桌面客户端」创建（明文一次）/重新生成/撤销；90 天到期与 14 天提醒；撤销对播放与请求的影响。
- 客户端连接：macOS 13+ universal、Windows 10+ x64；首次输入服务器地址 + 令牌；切换服务器/断开；未签名包启动方法（macOS 右键打开或 `xattr -dr com.apple.quarantine /Applications/PikPak.app`，Windows SmartScreen「更多信息 → 仍要运行」）。
- 桌面端功能边界：不操作本机文件、上传/下载目录使用服务端浏览器、隐藏的入口列表。
- 手动更新：默认从 Releases 下载；配置更新密钥与 `UpdateFeedURL/PublicKeyHex` 后的「检查更新」流程与 manifest 格式。
- 故障排查表：无法连接、`token_expired/revoked`、`client_too_old`、`server_too_old`、`user_inactive`、`fnos_unavailable`、反向代理缓冲导致 Range 异常。

`docs/cs-acceptance.md`：按 spec 6.2 展开可勾选清单（含测试环境、设备、步骤、预期、结果记录列），覆盖：独立端口与网关共存、token 生命周期与越权（桌面 token 调管理接口 404、伪造 `X-Trim-Userid` 401）、Range 播放与撤销中断、已提交下载继续、版本交叉（旧 fpk 2.7.1 与旧客户端）、功能边界与无 `window.prompt`、token 不泄露、Reverse proxy HTTPS、未签名启动、安装包与内存实测、workflow 产物。

- [ ] **Step 2: 更新 README、install.md 与版本**

- `README.md`：功能列表加「桌面客户端 / CS 模式」；安装/发布说明更新桌面产物与 workflow；结构加 `desktop/`、`cscontract/`；设计文档链接加本 spec。
- `docs/install.md`：更新「直接访问端口不会工作」的旧说明——飞牛网关 Web UI 仍需从桌面打开；新增 CS 端口 `8788`（token 鉴权）与桌面客户端连接说明链接。
- 版本：`Makefile` 的 `VERSION ?= 2.8.0`；运行 `make set-version VERSION=2.8.0` 同步 `manifest`（或直接修改并确认 `manifest` 中 `version=2.8.0`）。

- [ ] **Step 3: 最终验证**

Run:
```bash
go test ./...
make web
cd web && npm test
cd ../desktop && go test ./internal/...
cd .. && go build ./...
```
Expected: 全部 PASS；`go build ./...` 对根模块（cmd/pikpak）成功；确认 `git status` 仅包含预期文件。

- [ ] **Step 4: 提交**

```bash
git add docs/desktop-client.md docs/cs-acceptance.md README.md docs/install.md Makefile manifest
git commit -m "docs: document CS mode, desktop client and v2.8.0 release"
```

---

## 执行顺序与检查点

1. **关键验证 #1（独立端口入口）**：Task 1 → 2 → 3 → 4 → 5，Step 4 的 curl 验证必须在继续前通过。
2. **关键验证 #2（服务端视频 Range 绑定/撤销）**：Task 6；`TestDesktopStreamRevokedTokenFailsNextRange` 必须通过。
3. **前端与服务端联调**：Task 7 → 8 → 9 → 10。
4. **关键验证 #3（Wails v3 本地代理 + Range）**：Task 11 → 12（单测含流式/Range）→ 13（macOS/Windows 真机验证；缺真机则标记阻塞交 Athena 安排）。
5. **发布链路**：Task 14 → 15（workflow_dispatch 全绿）→ 16（文档、版本 2.8.0、端到端验收清单）。

每个任务结束都提交独立 commit；发现 spec 与代码不一致时先更新 spec 再改实现。不要一次性改写 `build-fpk.yml` 的现有行为；CS 入口的失败不得影响网关 Web 入口。