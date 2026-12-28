# Video Prepare Restore Confirmation Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Make 完整播放 confirm the restored copy before reporting success: persist every restore attempt and its pre-restore snapshot before the non-idempotent POST, continue confirming by task id or read-only directory polling, and never rotate accounts or resubmit while the outcome is pending.

**Architecture:** A new `restore_attempts` row is inserted atomically before `RestoreShare`; it stores the account, target/original name, size, and the pre-restore root / `Pack From Shared` file-id sets. A task id, when returned, is stored on that row and waited on; an empty or lost task id skips the task API and polls both folders for up to 15s (500ms interval) against the original snapshot. A copy is accepted only as the unique new `drive#file` matching original name and size across both folders; the relation is written and the pending row cleared in one transaction before rename.

**Tech Stack:** Go 1.27, SQLite (modernc.org/sqlite), net/http mock tests, `slog` + applog.

**Spec:** PPY-70 issue comments `01a2b88f-b199-79f2-9c9f-f5379d743726` and `01a2b891-802c-7333-aafa-4491dd456a8c`.

## Global Constraints

- Restore POST must be sent at most once per pending attempt; retries resume the stored attempt without calling `makeRoom` or `RestoreShare`.
- The pre-restore attempt + snapshot must be durable in SQLite before the first POST.
- Empty `task_id` is never treated as COMPLETE and never calls `/drive/v1/tasks/...`.
- Directory matching only accepts new live `drive#file` entries with matching original name and size, unique across root and `Pack From Shared`.
- Do not register any copy when candidates are zero or multiple; keep the pending row.
- Logs must include task-id presence (`has_task_id`), directory query rounds (`rounds`), and candidate count (`candidates`).
- Keep git identity untouched (managed bot identity).

---

### Task 1: Persist restore attempts

**Files:**
- Modify: `internal/store/migrate.go` (append migration)
- Create: `internal/store/restore_attempts.go`
- Test: `internal/store/restore_attempts_test.go`

**Interfaces:**
- Produces:
  - `type RestoreAttempt struct { ShareID, FileID, AccountID, TaskID, ShareFileName, TargetName, Owner string; Size int64; BeforeRoot, BeforePack []string; CreatedAt, UpdatedAt time.Time }`
  - `func (s *Store) CreateRestoreAttempt(ctx context.Context, uid int, a RestoreAttempt) (RestoreAttempt, bool, error)` — inserts atomically; `created=false` returns the existing row.
  - `func (s *Store) GetRestoreAttempt(ctx context.Context, uid int, shareID, fileID string) (RestoreAttempt, error)`
  - `func (s *Store) SetRestoreAttemptTaskID(ctx context.Context, uid int, shareID, fileID, taskID string) error`
  - `func (s *Store) ConfirmRestoreAttempt(ctx context.Context, uid int, shareID, fileID string, copy ShareFileCopy) error` — transaction: `putShareFileCopy` + delete attempt.
  - `func (s *Store) DeleteRestoreAttempt(ctx context.Context, uid int, shareID, fileID string) error`
  - `func (s *Store) DeleteRestoreAttemptsByAccount(ctx context.Context, uid int, accountID string) error`

- [ ] **Step 1: Add migration** with `restore_attempts` PK `(uid, share_id, share_file_id)`, snapshot columns `before_root`/`before_pack` JSON, `task_id`, metadata, timestamps.
- [ ] **Step 2: Write store tests** covering insert/conflict-returns-same-snapshot, user isolation, task-id update, confirm transaction (copy row exists + attempt gone), per-account delete, and reopen persistence.
- [ ] **Step 3: Implement store file; run targeted tests** (`go test ./internal/store -run RestoreAttempt`).
- [ ] **Step 4: Commit** store task.

### Task 2: Confirmation engine and prepare integration

**Files:**
- Create: `internal/httpapi/restore_attempt.go`
- Modify: `internal/httpapi/video_prepare.go`
- Modify: `internal/httpapi/routes_auth.go` (cleanup attempts on unbind)
- Test: `internal/httpapi/video_restore_test.go`, `internal/httpapi/routes_videos_test.go` (fake controls)

**Interfaces:**
- Produces:
  - `var restoreLocateTimeout = 15 * time.Second`, `var restoreLocateInterval = 500 * time.Millisecond`
  - `var errRestoreUnconfirmed = errors.New("转存结果暂未确认，请稍后再试")`
  - `func continueRestoreAttempt(ctx context.Context, deps Deps, uid int, attempt store.RestoreAttempt) (videoPrepareResult, error)`
  - `func restoreSubmitUncertain(err error) bool`
- `prepareVideo` checks `GetRestoreAttempt` after relation reuse and before account rotation; if found, calls `continueRestoreAttempt` and returns.
- `restoreOnAccount` snapshots, makes room, opens share, then `CreateRestoreAttempt` immediately before `RestoreShare`; if conflict, resumes existing attempt. On ambiguous submit error (transport/decode/5xx) preserve attempt and confirm read-only; on definitive API refusal delete attempt and rotate as before.
- `continueRestoreAttempt`: if `TaskID` present wait task, only call `noteRestoreTaskContext` for a real settled task; prefer `task.FileID` via `FileDetail`; otherwise (empty task id, no file id, or detail failure) poll root + `Pack From Shared` for up to 15s/500ms using stored snapshot. Unique name+size candidate → `ConfirmRestoreAttempt` (relation + pending delete atomically) → log → rename → `finishedVideoResult`. Zero/multiple/timeout → keep pending and return `errRestoreUnconfirmed`.
- Logs: `restore_submitted` adds `has_task_id`; `restore_locate_pending` has `has_task_id`, `stage`, `rounds`, `candidates`; `restore_located` adds `has_task_id`, `rounds`, `candidates`; add `restore_attempt_resume` / `restore_submit_uncertain`.

- [ ] **Step 1: Add failing HTTP tests** (Task 3 acceptance list below can be written together with this task).
- [ ] **Step 2: Implement helpers and refactor `video_prepare.go`; remove single-shot fallback that picks first unknown file and remove false "转存已完成" error.**
- [ ] **Step 3: Update unbind cleanup.**
- [ ] **Step 4: Run targeted tests.**

### Task 3: Acceptance regressions and full verification

**Files:**
- `internal/httpapi/video_restore_test.go`
- `internal/httpapi/routes_videos_test.go` (fake: configurable restore `task_id`, delayed visibility, task call counter, server URL)
- Update existing `TestPrepareErrorsOnlyWhenDiffCannotIdentify` to new pending/unconfirmed behavior.

- [ ] **Step 1: Release-shape mock** — `POST /drive/v1/share/restore` returns `{"task_id":""}`; restored file hidden for first two directory rounds, visible on third; assert ready with `df1`, relation registered, restore POST count 1, task API 0 calls, logs show `has_task_id=false`, `rounds=3`, `candidates=1`.
- [ ] **Step 2: Always missing** — timeout returns `errRestoreUnconfirmed` containing “转存结果暂未确认”; restore count 1; no relation; pending row retained with snapshot.
- [ ] **Step 3: Retry + simulated restart** — second prepare (fresh Sessions/Deps around same store) sees pending, does no cleanup/POST, resumes with original snapshot; when file later appears, confirms using pending and still restore count 1.
- [ ] **Step 4: Ambiguous candidates** — two new same-name/same-size files cause timeout, no relation, pending retained, restore count 1; wrong-name new file also not registered.
- [ ] **Step 5: Run targeted Go tests, then full `go test ./...` with repo Go toolchain; verify `go vet`/build.**
- [ ] **Step 6: Commit and report commit/tests.**
