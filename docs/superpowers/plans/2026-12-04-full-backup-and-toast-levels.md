# 完整备份（加密）与通知分级 Implementation Plan（2.2.0）

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 2.2.0 交付两件事——可选的「完整备份」（服务端整文档口令加密，导入自动合并账号/密钥），与通知三级（INFO/WARN/ERROR、ERROR 常驻、关闭改图标、消息中心移入侧边栏）。

**Architecture:** 后端新增 `POST /api/backup/full`（口令 → PBKDF2-HMAC-SHA256 60 万次 → AES-256-GCM → format 2 信封 JSON），`POST /api/restore` 扩展为可直接识破并解密信封，再把账号以「行+凭据成对、本机新 ID、本机主密钥重加密」的方式补缺合并。前端给备份卡片加完整备份选项与导入口令流程；toast 存储把 `ok` 改名 `info` 并加 `warn`，浮窗按等级配色、error 常驻、关闭按钮改图标，消息中心铃铛移入 `.sidebar-foot` 与「设置」同行。

**Tech Stack:** Go 1.27（标准库 `crypto/pbkdf2`、`crypto/aes`、`cipher`、`encoding/base64`）、React 19 + TypeScript、vitest（node 环境）、oxlint。

**Spec:** docs/superpowers/specs/2026-12-04-full-backup-and-toast-levels-design.md

## Global Constraints

- 不新增任何依赖（Go 与 npm 都不加）。
- 加密常量：`pbkdf2-sha256`、iterations `600000`、salt 16 字节、nonce 12 字节、AES-256-GCM 32 字节密钥、base64 标准编码。
- 口令长度 8–200；错误码：`backup_passphrase_short`、`backup_passphrase_required`、`backup_passphrase_wrong`、`bad_backup_format`、`backup_version_too_new`（沿用既有 `bad_json`、`backup_too_large`）。
- 版本号：Makefile `VERSION` 与 `manifest` 同步 `2.2.0`。
- i18n 每条 `Entry` 必须同时给 `zh-CN` 与 `en`。
- 后端零删除既有行为：format 1 明文备份与恢复保持可用。
- 每个 commit 结尾附 `Co-Authored-By: Claude Code <noreply@anthropic.com>`。
- 验证四件套：`npm test`、`npm run lint`、`npx tsc -b`、`go test ./...`（发布任务里跑全量；普通任务跑覆盖所改代码的定向测试）。

## Review Focus

1. 错误口令或被人篡改的完整备份 → 400，本地数据零改动（绝不半导入）——Task 3 测试（错口令、密文翻一位）。
2. 同一完整备份重复导入 → 账号不重复、本机既有凭据不被覆盖——Task 3 测试（两次导入同一文档）。
3. 非管理员：导出不含 `search_api_key`，导入含它的文件不写入；管理员仅在本机为空时写入——Task 2、Task 3 测试。
4. 旧 format 1 明文备份导入行为不变（设置覆盖、收藏只补）——Task 3 回归测试。
5. ERROR 浮窗常驻、INFO/WARN 5 秒自动关——Task 6 的 `autoDismissMs` 纯函数测试 + Task 7 使用它。

---

### Task 1: 备份加密模块（信封 + PBKDF2 + AES-GCM）

**Files:**
- Create: `internal/httpapi/backup_crypto.go`
- Create: `internal/httpapi/backup_crypto_test.go`

**Interfaces:**
- Consumes: `backupDocument`（同包，`internal/httpapi/routes_backup.go`）。
- Produces:
  - 常量 `backupCryptoFormat = 2`、`backupKDF = "pbkdf2-sha256"`、`backupIterations = 600000`、`backupSaltLen = 16`、`backupNonceLen = 12`、`backupMinPassphrase = 8`、`backupMaxPassphrase = 200`
  - `type backupEnvelope struct { Format int; Encrypted bool; KDF string; Iterations int; Salt string; Nonce string; Ciphertext string }`（JSON 标签 `format/encrypted/kdf/iterations/salt/nonce/ciphertext`）
  - `var errBackupPassphrase error`、`var errBackupEnvelope error`
  - `func encryptBackupDoc(passphrase string, doc backupDocument) (backupEnvelope, error)`
  - `func decryptBackupEnvelope(env backupEnvelope, passphrase string) (backupDocument, error)`
  - `func validBackupPassphrase(s string) bool`（长度 8–200）

- [ ] **Step 1: Write the failing tests**

在 `internal/httpapi/backup_crypto_test.go`：

```go
func TestBackupEnvelopeRoundTrip(t *testing.T) {
    doc := backupDocument{Format: backupCryptoFormat, AppVersion: "2.2.0",
        Settings: map[string]string{"language": "en"},
        ShareFavorites: []backupShareFavorite{{ShareID: "s1", Title: "t", PassCode: "1234"}}}
    env, err := encryptBackupDoc("correct horse battery", doc)
    if err != nil { t.Fatal(err) }
    if env.Format != 2 || !env.Encrypted || env.KDF != "pbkdf2-sha256" || env.Iterations != 600000 {
        t.Fatalf("bad envelope header: %+v", env)
    }
    got, err := decryptBackupEnvelope(env, "correct horse battery")
    if err != nil { t.Fatal(err) }
    if got.AppVersion != "2.2.0" || got.Settings["language"] != "en" || got.ShareFavorites[0].PassCode != "1234" {
        t.Fatalf("round trip lost data: %+v", got)
    }
}

func TestBackupEnvelopeWrongPassphrase(t *testing.T) {
    env, _ := encryptBackupDoc("correct horse battery", backupDocument{Format: 2})
    if _, err := decryptBackupEnvelope(env, "wrong passphrase!"); !errors.Is(err, errBackupPassphrase) {
        t.Fatalf("want errBackupPassphrase, got %v", err)
    }
}

func TestBackupEnvelopeTampered(t *testing.T) {
    env, _ := encryptBackupDoc("correct horse battery", backupDocument{Format: 2})
    raw, _ := base64.StdEncoding.DecodeString(env.Ciphertext)
    raw[0] ^= 0xff
    env.Ciphertext = base64.StdEncoding.EncodeToString(raw)
    if _, err := decryptBackupEnvelope(env, "correct horse battery"); !errors.Is(err, errBackupPassphrase) {
        t.Fatalf("tampering must fail GCM open, got %v", err)
    }
}

func TestBackupEnvelopeRejectsBadHeader(t *testing.T) {
    good, _ := encryptBackupDoc("correct horse battery", backupDocument{Format: 2})
    cases := []backupEnvelope{good, good, good, good}
    cases[0].KDF = "md5"; cases[1].Format = 3; cases[2].Salt = "not-base64"; cases[3].Iterations = 1
    for i, env := range cases {
        if _, err := decryptBackupEnvelope(env, "correct horse battery"); !errors.Is(err, errBackupEnvelope) {
            t.Fatalf("case %d: want errBackupEnvelope, got %v", i, err)
        }
    }
}

func TestValidBackupPassphrase(t *testing.T) {
    if validBackupPassphrase("1234567") || !validBackupPassphrase("12345678") || validBackupPassphrase(strings.Repeat("x", 201)) {
        t.Fatal("length bounds are 8..200")
    }
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/httpapi/ -run 'TestBackupEnvelope|TestValidBackupPassphrase' -v`
Expected: FAIL（未定义符号）。

- [ ] **Step 3: Implement `internal/httpapi/backup_crypto.go`**

签名与常量见 Interfaces。要点：`pbkdf2.Key(sha256.New, passphrase, salt, iterations, 32)`（Go 1.27 标准库，返回 `([]byte, error)`）；`cipher.NewGCM` + `Seal/Open`，AAD 为空；解密接受 `env.Iterations` 但限定区间 `1000..10000000`；base64/JSON 解析失败或 GCM Open 失败分别映射 `errBackupEnvelope`（头/编码问题）与 `errBackupPassphrase`（Open 失败，含错口令与篡改两种原因，注释写明合一的理由；解密后 JSON 非法也归 `errBackupEnvelope`）。加密时校验 `validBackupPassphrase`，非法返回 `errBackupPassphrase`。

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/httpapi/ -run 'TestBackupEnvelope|TestValidBackupPassphrase' -v`
Expected: PASS。

- [ ] **Step 5: Commit**

```bash
git add internal/httpapi/backup_crypto.go internal/httpapi/backup_crypto_test.go
git commit -m "feat(backup): add passphrase envelope crypto for full backups"
```

---

### Task 2: 完整备份导出端点 `POST /api/backup/full`

**Files:**
- Modify: `internal/httpapi/routes_backup.go`（`backupDocument` 加 `Accounts`、新增 `backupAccount`、`buildFullBackup`、注册路由）
- Test: `internal/httpapi/routes_backup_test.go`

**Interfaces:**
- Consumes: Task 1 的 `encryptBackupDoc`、`validBackupPassphrase`；既有 `buildBackup`、`store.ListAccounts`、`store.GetAccountCredential`、`store.GetSetting`、`fnos.IdentityFrom`。
- Produces:
  - `type backupAccount struct { PikPakSub, DisplayName, Avatar, VIPType, VIPExpire, Status, BoundAt, AuthType, ClientID, AccessToken, RefreshToken, DeviceID, AccessExpiresAt, RefreshExpiresAt, Scopes string }`（JSON 标签全 snake_case，与 spec 一致）
  - `func buildFullBackup(ctx context.Context, deps Deps, uid int, isAdmin bool) (backupDocument, error)`
  - `restoreResult` 增加 `Accounts restoreCounts \`json:"accounts"\``（本任务只加字段，Task 3 填值）

- [ ] **Step 1: Write the failing tests**

在 `routes_backup_test.go`（复用该文件既有的 store/deps 测试夹具）：

```go
func TestFullBackupEncryptsAndIncludesAccounts(t *testing.T) {
    // seed: one account with credential (tokens "access-1"/"refresh-1"), one status-only row
    // POST /api/backup/full {"passphrase":"correct horse battery"} as non-admin
    // assert 200, JSON has encrypted=true, format=2, kdf=pbkdf2-sha256
    // decrypt with decryptBackupEnvelope: accounts has exactly the credential-bearing account,
    //   tokens equal seeded values; settings has no "search_api_key" key
}

func TestFullBackupPassphraseValidation(t *testing.T) {
    // "short" -> 400 code backup_passphrase_short; missing body field -> same
}

func TestFullBackupAdminIncludesSearchKey(t *testing.T) {
    // seed global setting search_api_key=sk-test; admin identity
    // decrypt response: settings["search_api_key"] == "sk-test"
    // same request as non-admin: key absent
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/httpapi/ -run 'TestFullBackup' -v`
Expected: FAIL（路由不存在 / 符号未定义）。

- [ ] **Step 3: Implement**

- `backupDocument` 增加 `Accounts []backupAccount \`json:"accounts,omitempty"\``。
- `buildFullBackup`：调用 `buildBackup` 后 `doc.Format = backupCryptoFormat`；遍历 `st.ListAccounts(ctx, uid)`，跳过 `ID == ""`；`st.GetAccountCredential(ctx, uid, a.ID)`，`ErrNotFound` 跳过（状态占位行不是登录信息），其余错误上抛；把账号显示字段 + 凭据字段（`auth_type/client_id/access_token/refresh_token/device_id` + 两个时间用 `backupTime`）」追加进 `doc.Accounts`。`isAdmin` 时 `GetSetting("search_api_key")` 非空则写入 `doc.Settings["search_api_key"]`。
- 注册 `mux.HandleFunc("POST /api/backup/full", ...)`：`requireJSONBody`；`MaxBytesReader` 1 MiB；解码 `struct{ Passphrase string \`json:"passphrase"\` }`；`!validBackupPassphrase` → 400 `backup_passphrase_short`；`buildFullBackup(..., id.IsAdmin)`；`encryptBackupDoc`；响应头同 `GET /api/backup`，文件名为 `pikpak-backup-full-` + `time.Now().Format("20060102") + ".json"`；`json.NewEncoder` 写信封。

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/httpapi/ -run 'TestFullBackup' -v`
Expect: PASS。

- [ ] **Step 5: Commit**

```bash
git add internal/httpapi/routes_backup.go internal/httpapi/routes_backup_test.go
git commit -m "feat(backup): export encrypted full backups with accounts and admin key"
```

---

### Task 3: 导入解密 + 账号合并 + 密钥规则

**Files:**
- Modify: `internal/httpapi/routes_backup.go`（restore 处理器、`restoreBackup` 签名与账号段、`restoreResult`）
- Test: `internal/httpapi/routes_backup_test.go`、视需要 `internal/store/backup_test.go`

**Interfaces:**
- Consumes: Task 1 解密；Task 2 的 `backupAccount`、`restoreResult.Accounts`；`store.NewAccountID`、`store.PutAccount`、`store.PutCredential`、`store.AccountIDBySub`、`store.ListAccounts`、`store.GetAccountCredential`。
- Produces: `func restoreBackup(ctx context.Context, deps Deps, uid int, isAdmin bool, doc backupDocument) (restoreResult, error)`（新增 `isAdmin` 形参；旧调用点同步改）。

- [ ] **Step 1: Write the failing tests**

```go
func TestRestoreEncryptedFullBackupMergesAccounts(t *testing.T) {
    // source export built via buildFullBackup for a seeded account; encryptBackupDoc
    // POST /api/restore with envelope + passphrase into a fresh uid
    // assert result.accounts.added == 1; store.GetAccountCredential(newUid, addedID)
    //   returns the original tokens (re-encrypted under local key)
    // POST the same body again: result.accounts.skipped == 1 and pixel-identical rows
}

func TestRestoreWrongPassphraseLeavesDataAlone(t *testing.T) {
    // correct envelope posted with "wrong passphrase!" -> 400 backup_passphrase_wrong;
    // share_favorites/settings/accounts counts unchanged
}

func TestRestoreSearchKeyRules(t *testing.T) {
    // non-admin restoring doc with settings["search_api_key"] -> global setting untouched
    // admin with empty local -> written; admin with existing local value -> untouched
    // plain format-1 hand-written key follows the same admin+empty rule
}

func TestRestorePlainFormatStillWorks(t *testing.T) {
    // existing format-1 body path: document.Format==1 accepted; accounts absent
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/httpapi/ -run 'TestRestore' -v`
Expected: FAIL。

- [ ] **Step 3: Implement**

- 抽出 `readBackupBody(w, r) ([]byte, bool)`（`requireJSONBody` + `MaxBytesReader(maxBackupBytes)` + `io.ReadAll`，错误码保持 `backup_too_large` / `bad_json`）；restore 用它。
- 识别：`var probe struct{ Encrypted bool \`json:"encrypted"\` }`；为 true 时解码 `struct { backupEnvelope; Passphrase string \`json:"passphrase"\` }`，空口令 → 400 `backup_passphrase_required`，`decryptBackupEnvelope` 的 `errBackupPassphrase` → 400 `backup_passphrase_wrong`、`errBackupEnvelope` → 400 `bad_backup_format`；内层 `doc.Format != backupCryptoFormat` → `bad_backup_format`。为 false 时解码 `backupDocument`，`doc.Format != backupFormat` → `bad_backup_format`（现状）。
- 版本检查 `versionNewer(doc.AppVersion, current)` 对两条路径都在解密后执行。
- `restoreBackup(..., isAdmin, doc)`：设置循环里 `search_api_key` 先判 `isAdmin`，再判本机 `GetSetting` 非空则跳过；其余照旧。
- 账号合并：`for _, item := range doc.Accounts`——`matchesLocalAccount(ctx, st, uid, item)` 为真则 `result.Accounts.Skipped++`；否者 `store.NewAccountID()`、状态归一（`active|reauth_required|disabled` 之外一律 `active`）、`PutAccount`、`PutCredential`（时间用 `parseBackupTime`），`result.Accounts.Added++`。匹配规则：`pikpak_sub` 非空用 `AccountIDBySub`；否则 `client_id`/`device_id` 至少一个非空时遍历本机 `ListAccounts` + `GetAccountCredential` 比较二者；都没有匹配键则视为不匹配（新增）。

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/httpapi/ -run 'TestRestore' -v` → PASS；再 `go test ./internal/httpapi/ ./internal/store/` → PASS。

- [ ] **Step 5: Commit**

```bash
git add internal/httpapi/routes_backup.go internal/httpapi/routes_backup_test.go
git commit -m "feat(backup): restore encrypted full backups and merge accounts"
```

---

### Task 4: 前端备份辅助（API + backup.ts）

**Files:**
- Modify: `web/src/api.ts`、`web/src/backup.ts`
- Test: `web/src/backup.test.ts`

**Interfaces:**
- Produces:
  - `apiDownloadPost(path: string, data: unknown): Promise<{ blob: Blob; filename: string }>`（`api.ts`，POST JSON，错误处理与 `apiDownload` 相同）
  - `isEncryptedBackup(text: string): boolean`（`backup.ts`；JSON 解析失败返回 false，`encrypted === true` 返回 true）
  - `attachPassphrase(text: string, passphrase: string): string`（`backup.ts`；解析后加 `passphrase` 字段再序列化）
  - `RestoreResult` 增加 `accounts: { added: number; skipped: number }`；`restoreSummary` 增加一行 `t('backup.summary_accounts')`（`{a}`、`{s}`）

- [ ] **Step 1: Write the failing tests**

`backup.test.ts` 追加：

```ts
it('detects encrypted backups and leaves plain files alone', () => {
  expect(isEncryptedBackup('{"format":2,"encrypted":true}')).toBe(true)
  expect(isEncryptedBackup('{"format":1}')).toBe(false)
  expect(isEncryptedBackup('not json')).toBe(false)
})
it('attaches a passphrase without dropping envelope fields', () => {
  const out = JSON.parse(attachPassphrase('{"format":2,"encrypted":true}', 'correct horse battery'))
  expect(out.passphrase).toBe('correct horse battery')
  expect(out.encrypted).toBe(true)
})
it('summarises account counts', () => {
  const s = restoreSummary({settings_overwritten:0, share_favorites:{added:0,skipped:0},
    video_favorites:{added:0,skipped:0}, video_groups:{added:0,merged:0}, accounts:{added:2,skipped:1}}, 'en')
  expect(s).toContain('2')
  expect(s).toContain('1')
})
```

- [ ] **Step 2: Run to fail**

Run: `npm test -- backup`（在 `web/`）
Expected: FAIL。

- [ ] **Step 3: Implement helpers**（签名见 Interfaces；`restoreSummary` 用既有 `parts.join` 逻辑追加账号行）

- [ ] **Step 4: Run to pass**

Run: `npm test -- backup` → PASS；`npx tsc -b` → 0。

- [ ] **Step 5: Commit**

```bash
git add web/src/api.ts web/src/backup.ts web/src/backup.test.ts
git commit -m "feat(web): helpers for encrypted full backups"
```

---

### Task 5: 设置页完整备份 UI + i18n

**Files:**
- Modify: `web/src/pages/Settings.tsx`（备份卡片与状态）
- Modify: `web/src/i18n.ts`（新增键与错误码文案）
- Test: 无 DOM 测试；由 Task 4 的纯函数覆盖计算部分

**Interfaces:**
- Consumes: Task 4 的 `apiDownloadPost`、`isEncryptedBackup`、`attachPassphrase`、`restoreSummary`；既有 `notify`、`t`、`apiUploadJSON`、`load()`。

- [ ] **Step 1: Implement the card**

- 状态：`fullBackup`（复选框）、`pass`、`pass2`、`pendingBackup: { text: string } | null`、`importPass`。
- 勾选复选框后显示两个口令输入（`type="password"`，`autoComplete="new-password"`）与提示 `t('backup.full_warning')`。
- `exportBackup()`：勾选时先校验 `pass.length >= 8`（否则 `notify(t('backup.passphrase_short'), 'warn')` 并返回）且 `pass === pass2`（否则 `notify(t('backup.passphrase_mismatch'), 'warn')`）；通过后 `apiDownloadPost('backup/full', { passphrase: pass })`，下载逻辑与现状相同。
- `onBackupFilePicked`：读文本；`isEncryptedBackup(text)` → `setPendingBackup({ text })`；否则直接 `restoreBackupFile(text)`。
- 卡片内 pending 时显示「该备份已加密，请输入口令」行：口令输入 + 确定（`restoreBackupFile(attachPassphrase(pending.text, importPass))`，空口令 `notify(..., 'warn')`）+ 取消。
- 恢复成功后：`notify(restoreSummary(result, lang), 'info')`、`await load()`、`window.dispatchEvent(new Event('pikpak:account-changed'))`。
- 导出成功通知维持 `'info'`（等级改名在 Task 6 统一收口；本任务新增处先写 `'info'`）。

- [ ] **Step 2: i18n keys**（zh-CN + en 各一份，`Entry` 类型强制）

`backup.full_checkbox`「包含登录信息与密钥（完整备份）」；`backup.passphrase`「备份口令（至少 8 位）」；`backup.passphrase_confirm`「确认口令」；`backup.passphrase_short`「口令至少 8 位」；`backup.passphrase_mismatch`「两次输入的口令不一致」；`backup.import_passphrase`「该备份已加密，请输入口令」；`backup.unlock`「解密并导入」；`backup.summary_accounts`「账号新增 {a}、已存在 {s}」；`backup.full_warning`「完整备份含登录凭证与应用密钥，请妥善保管」。`errorMessages` 增加：`backup_passphrase_wrong`「备份口令不正确」、`backup_passphrase_required`「请输入备份口令」、`backup_passphrase_short`（同文案）。

- [ ] **Step 3: Verify**

Run: `web/` 下 `npx tsc -b` → 0；`npm run lint` → 0；`npm test` → 全绿。手工心智检查：明文文件流程未变。

- [ ] **Step 4: Commit**

```bash
git add web/src/pages/Settings.tsx web/src/i18n.ts
git commit -m "feat(web): full-backup option with passphrase in settings"
```

---

### Task 6: 通知等级存储（info/warn/error + 关闭时长纯函数）

**Files:**
- Modify: `web/src/toast.ts`、`web/src/toast.test.ts`
- 机械改名：`web/src` 下所有以 `'ok'` 作为通知等级的调用点（`notify(..., 'ok')`）改为 `'info'`（用 `grep -rn "'ok'" web/src` 逐条确认语境，只改通知等级，不改其它字符串）

**Interfaces:**
- Produces: `export type ToastKind = 'info' | 'warn' | 'error'`；`export const toastAutoCloseMs = 5000`；`export function autoDismissMs(kind: ToastKind): number`（`error` → 0，其余 → `toastAutoCloseMs`）；`notify(message, kind: ToastKind = 'error', detail?)` 不变；`Message`/`Toast.kind` 新类型。

- [ ] **Step 1: Write failing tests**

```ts
it('only info and warn auto-dismiss', () => {
  expect(autoDismissMs('error')).toBe(0)
  expect(autoDismissMs('info')).toBe(5000)
  expect(autoDismissMs('warn')).toBe(5000)
})
it('records warn and info history without deduping across kinds', () => {
  resetToasts()
  notify('same line', 'info'); notify('same line', 'warn')
  expect(getHistory().length).toBe(2)
})
```

- [ ] **Step 2: Run to fail** — `npm test -- toast` → FAIL。

- [ ] **Step 3: Implement** — 改类型、加 `autoDismissMs`；全量改调用点（`Settings.tsx`、`Files.tsx`、`ShareBrowser.tsx`、`Player.tsx`、`AccountSection.tsx` 等所有 `notify(..., 'ok')`）；更新既有 toast 测试中的 `'ok'`。

- [ ] **Step 4: Verify** — `npm test` → 全绿；`npx tsc -b` → 0。

- [ ] **Step 5: Commit**

```bash
git add web/src
git commit -m "feat(web): toast levels info/warn/error and auto-dismiss policy"
```

---

### Task 7: 浮窗与历史视觉（配色、常驻、图标关闭、圆点）

**Files:**
- Modify: `web/src/components/Toaster.tsx`、`web/src/components/MessageCenter.tsx`、`web/src/index.css`

**Interfaces:**
- Consumes: Task 6 的 `ToastKind`、`autoDismissMs`。

- [ ] **Step 1: Implement Toaster**

- `className` 由 `toast ok` 改为 `toast ${toast.kind}`（error 也用显式类）。
- 自动关闭 effect 只对 `autoDismissMs(toast.kind) > 0` 的条目设计时器（时长用 `autoDismissMs`）。
- 关闭按钮由文字「关闭」改为 `CloseIcon size={14}` 图标按钮：`icon-btn`、`aria-label={t('common.close')}`、`title={t('common.close')}`；详情/收起仍为文字链接。

- [ ] **Step 2: Implement MessageCenter**

- 圆点：`className={\`msg-dot ${m.kind}\`}`；详情展开条件改为 `m.detail`（不限 error），按钮与 `<pre>` 同步放宽。
- 历史头部与逻辑不变。

- [ ] **Step 3: CSS**

- `:root` 与暗色块加 `--warn`（亮 `#b45309`、暗 `#fbbf24`）。
- `.toast` 基础边框改为显式分级：`.toast.error { border-color: var(--error) } + .toast-message { color: var(--error) }`；`.toast.info { border-color: var(--border) } + .toast-message { color: var(--fg) }`；`.toast.warn { border-color: var(--warn) } + .toast-message { color: var(--warn) }`；删除 `.toast.ok` 规则；`.toast-message` 默认色去掉（由分级类给）。
- `.msg-dot.error` = `var(--error)`；`.msg-dot.warn` = `var(--warn)`；`.msg-dot.info` = `var(--border)`；删除 `.msg-dot.ok`。

- [ ] **Step 4: Verify** — `npx tsc -b`、`npm run lint`、`npm test` 全绿；用 DevTools 心智核对类名与实际渲染分支一致（无 DOM 测试栈，发布冒烟兜底）。

- [ ] **Step 5: Commit**

```bash
git add web/src/components/Toaster.tsx web/src/components/MessageCenter.tsx web/src/index.css
git commit -m "feat(web): level-coloured toasts, persistent errors, icon close"
```

---

### Task 8: 消息中心移入侧边栏

**Files:**
- Modify: `web/src/App.tsx`（`.sidebar-foot` 设置行 + 移除顶层挂载）
- Modify: `web/src/index.css`（`.sidebar-settings-row`、`.msg-root`/`.msg-panel` 定位）
- Modify: `web/src/components/MessageCenter.tsx`（注释/结构如需）

**Interfaces:**
- Consumes: 既有 `MessageCenter`、`BellIcon`、`navIcons['/settings']`。

- [ ] **Step 1: Implement App.tsx**

- 删除 App 顶层 `<MessageCenter />`（Toaster 旁那处）。
- `.sidebar-foot` 中 `/settings` 的 `NavLink` 与 `<MessageCenter />` 包进 `<div className="sidebar-settings-row">`，设置导航保持原 className 计算，铃铛在其右。

- [ ] **Step 2: CSS**

```css
.sidebar-settings-row { display: flex; align-items: center; gap: 4px; }
.sidebar-settings-row .nav-item { flex: 1; min-width: 0; }
.msg-root { position: relative; z-index: 70; }          /* 取代 fixed 右上角 */
.msg-panel { position: absolute; bottom: calc(100% + 6px); right: 0; top: auto; /* 其余保持 */ }
```

- [ ] **Step 3: Verify** — `npx tsc -b`、`npm run lint`、`npm test` 全绿；心智检查：面板向上展开、点外关闭与排序逻辑未动。

- [ ] **Step 4: Commit**

```bash
git add web/src/App.tsx web/src/index.css web/src/components/MessageCenter.tsx
git commit -m "feat(web): move message centre into the sidebar footer"
```

---

### Task 9: Files 后台刷新降级为 WARN

**Files:**
- Modify: `web/src/pages/Files.tsx`（refreshQuiet）
- Modify: `web/src/i18n.ts`（`cache.refresh_failed`）

- [ ] **Step 1: Implement**

- `refreshQuiet` 内 `apiGet` → `apiGetQuiet`（前台 `fetchPage` 不动）。
- catch 改为：`if (id === reqId.current) notify(t('cache.refresh_failed'), 'warn', e instanceof ApiError ? e.detail : (e as Error).message)`（不再跳过 ApiError——quiet 请求不会自动报错）。
- i18n：`cache.refresh_failed`「后台刷新失败，仍显示缓存内容」/「Background refresh failed; showing cached content」。

- [ ] **Step 2: Verify** — `npx tsc -b`、`npm run lint`、`npm test` 全绿；确认 fetchPage 的 ApiError-gating 未变。

- [ ] **Step 3: Commit**

```bash
git add web/src/pages/Files.tsx web/src/i18n.ts
git commit -m "feat(web): background refresh failures warn instead of error"
```

---

### Task 10: 版本 2.2.0 + 冒烟清单 + 构建

**Files:**
- Modify: `Makefile`（`VERSION ?= 2.2.0`）
- Modify: `manifest`（`version=2.2.0`）
- Modify: `docs/smoke-checklist-multi-account.md`（新增分组 M/N）

- [ ] **Step 1: Version bump**（两处 2.2.0）

- [ ] **Step 2: Smoke checklist**（编号顺延现有末尾，新增两组）

M. 完整备份（v2.2.0）：完整备份导出→在另一环境导入后账号直接可用（无需重新绑定）；错误口令/篡改文件被拒且本地数据不变；同一文件重复导入不产生重复账号；非管理员导出文件不含搜索密钥、导入他人的完整备份不写入密钥；账号与收藏合并不覆盖本机已有。
N. 通知分级与消息中心（v2.2.0）：INFO/WARN/ERROR 边框配色可辨；ERROR 不自动消失、需点 × 关闭；INFO/WARN 5 秒自动关闭；关闭按钮为图标；铃铛位于侧边栏底部、与「设置」同行靠右；面板向上展开、单删/清空/角标/点外关闭正常。

- [ ] **Step 3: Full verification** — `npm test`、`npm run lint`、`npx tsc -b`、`go test ./...` 全绿。

- [ ] **Step 4: Build & deliver**

```bash
make fpk
cp dist/pikpak-2.2.0-x86.fpk /Users/fengyao/remote/fn-private/pikpak-2.2.0-x86.fpk
```

- [ ] **Step 5: Commit**

```bash
git add Makefile manifest docs/smoke-checklist-multi-account.md
git commit -m "chore: release 2.2.0"
```
