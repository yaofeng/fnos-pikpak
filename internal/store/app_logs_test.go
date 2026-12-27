package store

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestQueryAppLogsIsolatesUsersAndFilters(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	recent := now.Add(-time.Hour)

	err := s.InsertAppLogs(ctx, []AppLogEntry{
		{TS: recent.Add(-3 * time.Minute), UID: 1000, Level: "INFO", Msg: "first", RequestID: "req-a", Fields: map[string]any{"task_id": "task-1", "stage": "start"}},
		{TS: recent.Add(-2 * time.Minute), UID: 1000, Level: "WARN", Msg: "second 转存失败", RequestID: "req-a", Fields: map[string]any{"task_id": "task-1", "stage": "locate"}},
		{TS: recent.Add(-time.Minute), UID: 1000, Level: "ERROR", Msg: "third", RequestID: "req-b", Fields: map[string]any{"task_id": "task-2"}},
		{TS: recent, UID: 2000, Level: "ERROR", Msg: "other user", RequestID: "req-a", Fields: map[string]any{"task_id": "task-1"}},
		{TS: recent, UID: 0, Level: "ERROR", Msg: "system event", RequestID: "req-a"},
	})
	if err != nil {
		t.Fatalf("InsertAppLogs: %v", err)
	}

	rows, err := s.QueryAppLogs(ctx, 1000, AppLogFilter{Now: now})
	if err != nil {
		t.Fatalf("QueryAppLogs: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("user 1000 rows = %d, want 3: %+v", len(rows), rows)
	}
	for _, row := range rows {
		if row.UID != 1000 {
			t.Fatalf("row leaked from uid %d: %+v", row.UID, row)
		}
	}
	if rows[0].Msg != "third" || rows[1].Msg != "second 转存失败" || rows[2].Msg != "first" {
		t.Fatalf("default order = [%s, %s, %s]", rows[0].Msg, rows[1].Msg, rows[2].Msg)
	}

	// Filters never cross the uid boundary: uid 1000 asking for user 2000's
	// request id still only reads its own row.
	byReq, err := s.QueryAppLogs(ctx, 1000, AppLogFilter{Now: now, RequestID: "req-a", Order: "asc"})
	if err != nil {
		t.Fatalf("query request: %v", err)
	}
	if len(byReq) != 2 || byReq[0].Msg != "first" || byReq[1].Msg != "second 转存失败" {
		t.Fatalf("request timeline = %+v", byReq)
	}
	other, err := s.QueryAppLogs(ctx, 1000, AppLogFilter{Now: now, Q: "other"})
	if err != nil || len(other) != 0 {
		t.Fatalf("keyword crossed users: rows=%+v err=%v", other, err)
	}
	if sys, err := s.QueryAppLogs(ctx, 1000, AppLogFilter{Now: now, Q: "system"}); err != nil || len(sys) != 0 {
		t.Fatalf("system row leaked: rows=%+v err=%v", sys, err)
	}

	// task_id, level, keyword (with LIKE wildcards escaped) and keyset paging.
	byTask, err := s.QueryAppLogs(ctx, 1000, AppLogFilter{Now: now, TaskID: "task-1"})
	if err != nil || len(byTask) != 2 {
		t.Fatalf("task filter = %+v err=%v", byTask, err)
	}
	byLevel, err := s.QueryAppLogs(ctx, 1000, AppLogFilter{Now: now, Level: "error"})
	if err != nil || len(byLevel) != 1 || byLevel[0].Msg != "third" {
		t.Fatalf("level filter = %+v err=%v", byLevel, err)
	}
	byQ, err := s.QueryAppLogs(ctx, 1000, AppLogFilter{Now: now, Q: "转存"})
	if err != nil || len(byQ) != 1 || byQ[0].Msg != "second 转存失败" {
		t.Fatalf("q filter = %+v err=%v", byQ, err)
	}
	if literal, err := s.QueryAppLogs(ctx, 1000, AppLogFilter{Now: now, Q: "%"}); err != nil || len(literal) != 0 {
		t.Fatalf("wildcard percent matched: %+v err=%v", literal, err)
	}
	page, err := s.QueryAppLogs(ctx, 1000, AppLogFilter{Now: now, Limit: 2})
	if err != nil || len(page) != 2 {
		t.Fatalf("first page = %d err=%v", len(page), err)
	}
	older, err := s.QueryAppLogs(ctx, 1000, AppLogFilter{Now: now, Limit: 2, BeforeID: page[1].ID})
	if err != nil || len(older) != 1 || older[0].Msg != "first" {
		t.Fatalf("older page = %+v err=%v", older, err)
	}

	// A filter on another user's uid is impossible: QueryAppLogs has no uid
	// field in its filter, only the argument, and that argument always binds.
	user2, err := s.QueryAppLogs(ctx, 2000, AppLogFilter{Now: now})
	if err != nil || len(user2) != 1 || user2[0].Msg != "other user" {
		t.Fatalf("uid 2000 = %+v err=%v", user2, err)
	}
}

func TestInsertAppLogsSanitizesAtPersistenceBoundary(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	entry := AppLogEntry{
		TS:        now,
		UID:       1000,
		Level:     "warning",
		Msg:       "token=rawtok999 Authorization: Bearer secret-bearer https://cdn.example/x?t=passcode",
		RequestID: "req secret/../../x",
		Fields: map[string]any{
			"token":               "raw-token",
			"pass_code":           "1234",
			"authorization":       "Bearer raw-auth",
			"password":            "p@ss",
			"api_key":             "keyval-1",
			"client_secret":       "s-1",
			"unknown_field":       "must-not-persist",
			"url":                 "https://cdn.example/file.mp4?t=secret-token&x=1#frag",
			"stream_url":          "https://cdn.example/stream/sf2?t=stream-secret",
			"direct_url":          "https://cdn.example/direct?signature=abc",
			"task_id":             "task-1",
			"error":               "upstream said Bearer leaked-token",
			"message":             strings.Repeat("a", 3000),
			"deleted_ids":         []string{"a", "b"},
			"request_id":          "duplicate-request-id",
			"share_id":            "VOabc123",
			"access_token_header": "x",
		},
	}
	if err := s.InsertAppLogs(ctx, []AppLogEntry{entry}); err != nil {
		t.Fatalf("InsertAppLogs: %v", err)
	}

	rows, err := s.QueryAppLogs(ctx, 1000, AppLogFilter{Now: now.Add(time.Minute)})
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows = %+v err=%v", rows, err)
	}
	row := rows[0]
	if row.Level != "WARN" {
		t.Fatalf("normalized level = %q", row.Level)
	}
	if row.RequestID != "reqsecretx" {
		t.Fatalf("request_id = %q", row.RequestID)
	}
	if strings.Contains(row.Msg, "rawtok999") || strings.Contains(row.Msg, "secret-bearer") || strings.Contains(row.Msg, "passcode") {
		t.Fatalf("msg leaked secret: %q", row.Msg)
	}
	if _, leaked := row.Fields["request_id"]; leaked {
		t.Fatal("request_id duplicated in fields column")
	}
	if _, leaked := row.Fields["unknown_field"]; leaked {
		t.Fatal("field outside allow-list persisted")
	}
	for _, key := range []string{"token", "pass_code", "authorization", "password", "api_key", "client_secret", "access_token_header"} {
		if got := row.Fields[key]; got != "<redacted>" {
			t.Fatalf("sensitive field %s = %v, want <redacted>", key, got)
		}
	}
	if got := row.Fields["url"]; got != "https://cdn.example/file.mp4" {
		t.Fatalf("url = %v", got)
	}
	if got := row.Fields["stream_url"]; got != "https://cdn.example/stream/sf2" {
		t.Fatalf("stream_url = %v", got)
	}
	if got := row.Fields["direct_url"]; got != "https://cdn.example/direct" {
		t.Fatalf("direct_url = %v", got)
	}
	if got, _ := row.Fields["error"].(string); strings.Contains(got, "leaked-token") || !strings.Contains(got, "<redacted>") {
		t.Fatalf("error field = %q", got)
	}
	if got, _ := row.Fields["message"].(string); len(got) > appLogMaxValueBytes {
		t.Fatalf("message length = %d, want <= %d", len(got), appLogMaxValueBytes)
	}

	// Inspect the raw stored bytes too: no secret may exist anywhere in the
	// row even if the query layer is bypassed.
	var msg, fields string
	if err := s.db.QueryRow(`SELECT msg, fields FROM app_logs WHERE id = ?`, row.ID).Scan(&msg, &fields); err != nil {
		t.Fatalf("raw select: %v", err)
	}
	raw := msg + " " + fields
	for _, secret := range []string{"raw-token", "secret-bearer", "secret-token", "stream-secret", "p@ss", "keyval-1", "s-1", "1234", "signature=abc", "must-not-persist", "rawtok999"} {
		if strings.Contains(raw, secret) {
			t.Fatalf("raw row still contains %q: %s", secret, raw)
		}
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(fields), &decoded); err != nil {
		t.Fatalf("fields not valid JSON: %v (%q)", err, fields)
	}
	if decoded["task_id"] != "task-1" || decoded["share_id"] != "VOabc123" {
		t.Fatalf("allowed fields lost: %v", decoded)
	}
}

func TestAppLogRetentionWindowAndSweep(t *testing.T) {
	oldNow := appLogNow
	fixedNow := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	appLogNow = func() time.Time { return fixedNow }
	t.Cleanup(func() { appLogNow = oldNow })

	s, _ := newStore(t)
	// Wait for Open's initial sweep on the empty table to finish so the
	// explicit RunAppLogRetention below owns the deletion count.
	time.Sleep(10 * time.Millisecond)
	ctx := context.Background()
	now := fixedNow
	oldTS := now.Add(-AppLogRetention - time.Minute)
	boundaryTS := now.Add(-AppLogRetention + time.Second)

	if err := s.InsertAppLogs(ctx, []AppLogEntry{
		{TS: oldTS, UID: 1000, Msg: "old"},
		{TS: now.Add(-24 * time.Hour), UID: 1000, Msg: "recent"},
		{TS: boundaryTS, UID: 1000, Msg: "just inside"},
	}); err != nil {
		t.Fatalf("InsertAppLogs: %v", err)
	}

	// Query hides rows past the 7-day cutoff even before cleanup runs.
	rows, err := s.QueryAppLogs(ctx, 1000, AppLogFilter{Now: now})
	if err != nil {
		t.Fatalf("QueryAppLogs: %v", err)
	}
	for _, row := range rows {
		if row.Msg == "old" {
			t.Fatalf("query returned an 8-day-old row: %+v", row)
		}
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2: %+v", len(rows), rows)
	}

	// Explicit since_ms cannot reach before the cutoff either.
	rows, err = s.QueryAppLogs(ctx, 1000, AppLogFilter{Now: now, SinceMs: oldTS.Add(-time.Hour).UnixMilli()})
	if err != nil || len(rows) != 2 {
		t.Fatalf("since_ms widened the window: %d err=%v", len(rows), err)
	}

	deleted, err := s.RunAppLogRetention(ctx, now)
	if err != nil {
		t.Fatalf("RunAppLogRetention: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("deleted = %d, want 1", deleted)
	}
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM app_logs WHERE msg = 'old'`).Scan(&count); err != nil {
		t.Fatalf("count: %v", err)
	}
	if count != 0 {
		t.Fatalf("old row still stored: count=%d", count)
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM app_logs`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("remaining rows = %d err=%v", count, err)
	}
}

func TestAppLogsSurviveRestart(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "pikpak.db")
	keyPath := filepath.Join(dir, "secret.key")
	now := time.Now().UTC().Truncate(time.Second)

	st, err := Open(dbPath, keyPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := st.InsertAppLogs(context.Background(), []AppLogEntry{{
		TS: now, UID: 1000, Level: "INFO", Msg: "before restart",
		RequestID: "req-restart", Fields: map[string]any{"task_id": "task-9"},
	}}); err != nil {
		t.Fatalf("InsertAppLogs: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	reopened, err := Open(dbPath, keyPath)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	rows, err := reopened.QueryAppLogs(context.Background(), 1000, AppLogFilter{Now: now.Add(time.Hour), RequestID: "req-restart"})
	if err != nil {
		t.Fatalf("QueryAppLogs after reopen: %v", err)
	}
	if len(rows) != 1 || rows[0].Msg != "before restart" || rows[0].UID != 1000 {
		t.Fatalf("rows after reopen = %+v", rows)
	}
	if rows[0].Fields["task_id"] != "task-9" {
		t.Fatalf("fields after reopen = %+v", rows[0].Fields)
	}
}
