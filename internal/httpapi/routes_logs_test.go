package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"fnos-pikpak/cscontract"
	"fnos-pikpak/internal/applog"
	"fnos-pikpak/internal/pikpak"
	"fnos-pikpak/internal/store"
)

// installLogSink wires the applog fanout handler into the global logger and
// returns the logger for deps.Logger. Cleanup restores slog's previous default
// and flushes/closes the handler before the test store closes (LIFO).
func installLogSink(t *testing.T, st *store.Store) (*slog.Logger, *applog.Handler) {
	t.Helper()
	h := applog.NewHandler(st, slog.NewJSONHandler(io.Discard, nil))
	logger := slog.New(h)
	prev := slog.Default()
	slog.SetDefault(logger)
	t.Cleanup(func() {
		slog.SetDefault(prev)
		_ = h.Close()
	})
	return logger, h
}

func flushLogs(t *testing.T, h *applog.Handler) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := h.Flush(ctx); err != nil {
		t.Fatalf("Flush logs: %v", err)
	}
}

func getWithHeaders(t *testing.T, h http.Handler, path, uid string, admin bool) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if uid != "" {
		req.Header.Set("X-Trim-Userid", uid)
	}
	if admin {
		req.Header.Set("X-Trim-Isadmin", "1")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return rec, body
}

func logMessages(body map[string]any) []string {
	items, _ := body["items"].([]any)
	out := make([]string, 0, len(items))
	for _, raw := range items {
		item, _ := raw.(map[string]any)
		msg, _ := item["msg"].(string)
		out = append(out, msg)
	}
	return out
}

func assertOnlySeedMine(t *testing.T, label string, rec *httptest.ResponseRecorder, body map[string]any) {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("%s: status=%d body=%s", label, rec.Code, rec.Body)
	}
	msgs := logMessages(body)
	foundMine := false
	for _, msg := range msgs {
		switch {
		case msg == "seed-mine-1000":
			foundMine = true
		case strings.Contains(msg, "seed-other-2000"),
			strings.Contains(msg, "seed-system-0"),
			strings.Contains(msg, "seed-old-1000"):
			t.Fatalf("%s leaked another user/system/expired log: %v", label, msgs)
		}
	}
	if !foundMine {
		t.Fatalf("%s did not return the caller's own log: %v", label, msgs)
	}
}

// TestLogsAPIReturnsOnlyOwnRowsForUsersAndAdmins covers the acceptance rule
// that the log API is always scoped to the signed-in user, on both the web
// gateway and the desktop (CS) entry, including administrators and explicit
// scope=all / uid=<other> parameters.
func TestLogsAPIReturnsOnlyOwnRowsForUsersAndAdmins(t *testing.T) {
	deps, st := newAuthTestDeps(t, "http://127.0.0.1:1")
	bindTestUser(t, st, 1000)
	bindTestUser(t, st, 2000)
	logger, _ := installLogSink(t, st)
	deps.Logger = logger

	now := time.Now()
	if err := st.InsertAppLogs(context.Background(), []store.AppLogEntry{
		{TS: now.Add(-time.Minute), UID: 1000, Level: "INFO", Msg: "seed-mine-1000"},
		{TS: now.Add(-store.AppLogRetention - time.Hour), UID: 1000, Level: "INFO", Msg: "seed-old-1000"},
		{TS: now.Add(-time.Minute), UID: 2000, Level: "ERROR", Msg: "seed-other-2000"},
		{TS: now.Add(-time.Minute), UID: 0, Level: "WARN", Msg: "seed-system-0"},
	}); err != nil {
		t.Fatalf("seed logs: %v", err)
	}

	web := NewMux(deps)
	paths := []string{
		"/api/logs?limit=500",
		"/api/logs?limit=500&scope=all",
		"/api/logs?limit=500&uid=2000",
		"/api/logs?limit=500&scope=all&uid=2000",
		"/api/logs?limit=500&uid=0",
	}
	for _, admin := range []bool{false, true} {
		for _, path := range paths {
			rec, body := getWithHeaders(t, web, path, "1000", admin)
			assertOnlySeedMine(t, "web admin="+map[bool]string{true: "1", false: "0"}[admin]+" "+path, rec, body)
		}
	}
	// The other user (and an admin acting as that user) likewise sees only
	// their own row, never uid 1000 or system rows.
	for _, admin := range []bool{false, true} {
		rec, body := getWithHeaders(t, web, "/api/logs?limit=500&scope=all&uid=1000", "2000", admin)
		if rec.Code != http.StatusOK {
			t.Fatalf("uid 2000 admin=%v status=%d body=%s", admin, rec.Code, rec.Body)
		}
		found := false
		for _, msg := range logMessages(body) {
			if msg == "seed-other-2000" {
				found = true
			}
			if strings.Contains(msg, "seed-mine-1000") || strings.Contains(msg, "seed-system-0") || strings.Contains(msg, "seed-old-1000") {
				t.Fatalf("uid 2000 admin=%v leaked: %v", admin, logMessages(body))
			}
		}
		if !found {
			t.Fatalf("uid 2000 admin=%v missing own row: %v", admin, logMessages(body))
		}
	}

	// Desktop (CS) entry: the same isolation through a device token.
	deps.UserStatus = fakeUserStatus{active: true}
	plain := "pkdt_aaaaaaaaaaaaaaaa_testtoken"
	createDesktopTokenForTest(t, deps, 1000, "aaaaaaaaaaaaaaaa", plain, time.Now().Add(time.Hour))
	cs := NewDesktopMux(deps)
	for _, path := range paths {
		rec := desktopReq(cs, http.MethodGet, path, plain, "2.8.0")
		var body map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		assertOnlySeedMine(t, "cs "+path, rec, body)
	}
	// Even when a browser-like client also sends gateway-style admin/identity
	// headers to the CS entry, the token's uid wins and only its own row is
	// returned.
	req := httptest.NewRequest(http.MethodGet, "/api/logs?limit=500&scope=all&uid=2000", nil)
	req.Header.Set("Authorization", "Bearer "+plain)
	req.Header.Set(cscontract.HeaderClientVersion, "2.8.0")
	req.Header.Set("X-Trim-Userid", "2000")
	req.Header.Set("X-Trim-Isadmin", "1")
	recAdmin := httptest.NewRecorder()
	cs.ServeHTTP(recAdmin, req)
	var bodyAdmin map[string]any
	_ = json.Unmarshal(recAdmin.Body.Bytes(), &bodyAdmin)
	assertOnlySeedMine(t, "cs admin-header scope=all", recAdmin, bodyAdmin)

	// An unauthenticated desktop request is rejected and sees nothing.
	if rec := desktopReq(cs, http.MethodGet, "/api/logs", "", "2.8.0"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("cs without token status=%d body=%s", rec.Code, rec.Body)
	}
}

func TestLogsAPIHidesExpiredRowsAndReturnsRedactedFields(t *testing.T) {
	deps, st := newAuthTestDeps(t, "http://127.0.0.1:1")
	bindTestUser(t, st, 1000)
	logger, h := installLogSink(t, st)
	deps.Logger = logger
	web := NewMux(deps)

	now := time.Now()
	if err := st.InsertAppLogs(context.Background(), []store.AppLogEntry{
		{TS: now.Add(-8 * 24 * time.Hour), UID: 1000, Msg: "expired-event"},
		{TS: now.Add(-time.Minute), UID: 1000, Level: "ERROR", Msg: "recent-event",
			Fields: map[string]any{
				"token":      "raw-token-value",
				"url":        "https://cdn.example/video.mp4?t=signed-secret",
				"unknown":    "drop-me",
				"task_id":    "task-1",
				"error":      "Authorization: Bearer bearer-secret",
				"share_id":   "VOabc123",
				"file_id":    "df1",
				"elapsed_ms": 1234,
			}},
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}

	// Request with a signed path/query: the logged route must be the mux
	// template and never contain the raw id or token.
	getWithHeaders(t, web, "/api/videos/jobs/secret-file-id?t=signed-url-token", "1000", false)
	flushLogs(t, h)

	rec, body := getWithHeaders(t, web, "/api/logs?q=recent-event", "1000", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
	items, _ := body["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items = %v", body["items"])
	}
	item, _ := items[0].(map[string]any)
	fields, _ := item["fields"].(map[string]any)
	if fields["token"] != "<redacted>" {
		t.Fatalf("token = %v", fields["token"])
	}
	if fields["url"] != "https://cdn.example/video.mp4" {
		t.Fatalf("url = %v", fields["url"])
	}
	if _, ok := fields["unknown"]; ok {
		t.Fatalf("unknown field returned: %v", fields)
	}
	if fields["task_id"] != "task-1" || fields["share_id"] != "VOabc123" {
		t.Fatalf("allowed fields missing: %v", fields)
	}
	if got, _ := fields["error"].(string); strings.Contains(got, "bearer-secret") {
		t.Fatalf("error leaked bearer token: %q", got)
	}
	rawResp := rec.Body.String()
	for _, secret := range []string{"raw-token-value", "signed-secret", "bearer-secret", "drop-me"} {
		if strings.Contains(rawResp, secret) {
			t.Fatalf("response leaked %q: %s", secret, rawResp)
		}
	}

	// Default listing cannot reach the 8-day-old row.
	listRec, listBody := getWithHeaders(t, web, "/api/logs?limit=500", "1000", false)
	if listRec.Code != http.StatusOK {
		t.Fatalf("list status=%d body=%s", listRec.Code, listRec.Body)
	}
	for _, msg := range logMessages(listBody) {
		if msg == "expired-event" {
			t.Fatalf("expired row returned: %v", logMessages(listBody))
		}
	}
	// Narrowing with since_ms before the 7-day cutoff does not widen it.
	oldSince := now.Add(-30 * 24 * time.Hour).UnixMilli()
	_, sinceBody := getWithHeaders(t, web, "/api/logs?since_ms="+strconv.FormatInt(oldSince, 10), "1000", false)
	for _, msg := range logMessages(sinceBody) {
		if msg == "expired-event" {
			t.Fatalf("expired row returned via since_ms: %v", logMessages(sinceBody))
		}
	}

	// The request log row uses the mux pattern, not the raw path/query.
	rows, err := st.QueryAppLogs(context.Background(), 1000, store.AppLogFilter{Now: time.Now(), Limit: 500})
	if err != nil {
		t.Fatalf("QueryAppLogs: %v", err)
	}
	foundRoute := false
	for _, row := range rows {
		if row.Msg != "request" {
			continue
		}
		route, _ := row.Fields["route"].(string)
		if route == "GET /api/videos/jobs/{id}" {
			foundRoute = true
			raw, _ := json.Marshal(row.Fields)
			for _, secret := range []string{"secret-file-id", "signed-url-token"} {
				if strings.Contains(string(raw), secret) {
					t.Fatalf("request log fields leaked %q: %s", secret, raw)
				}
			}
		}
		if route != "" && strings.Contains(route, "secret-file-id") {
			t.Fatalf("request route is raw path: %q", route)
		}
	}
	if !foundRoute {
		t.Fatalf("request log with route template not found: %+v", rows)
	}
}

func TestLogsAPISurvivesStoreRestart(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "pikpak.db")
	keyPath := filepath.Join(dir, "secret.key")

	st, err := store.Open(dbPath, keyPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	// Insert before the restart. Use the API mux on the first store too so the
	// row shape matches production writes.
	if err := st.InsertAppLogs(context.Background(), []store.AppLogEntry{{
		TS: time.Now().Add(-time.Minute), UID: 1000, Level: "WARN", Msg: "before-restart",
		RequestID: "req-restart", Fields: map[string]any{"task_id": "task-7"},
	}}); err != nil {
		t.Fatalf("InsertAppLogs: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	reopened, err := store.Open(dbPath, keyPath)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	sessions := pikpak.NewSessionStore(reopened, pikpak.NewClient(pikpak.ClientOptions{}))
	deps := Deps{Version: "test", Store: reopened, Sessions: sessions}
	deps = PrepareDeps(deps)
	h := NewMux(deps)

	rec, body := getWithHeaders(t, h, "/api/logs?request_id=req-restart", "1000", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
	items, _ := body["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items after restart = %v", body["items"])
	}
	item, _ := items[0].(map[string]any)
	if item["msg"] != "before-restart" || item["request_id"] != "req-restart" {
		t.Fatalf("item after restart = %v", item)
	}
	fields, _ := item["fields"].(map[string]any)
	if fields["task_id"] != "task-7" {
		t.Fatalf("fields after restart = %v", fields)
	}
}

func apiItems(t *testing.T, h http.Handler, path, uid string) []map[string]any {
	t.Helper()
	rec, body := getWithHeaders(t, h, path, uid, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s status=%d body=%s", path, rec.Code, rec.Body)
	}
	raw, _ := body["items"].([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, v := range raw {
		if m, ok := v.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

// TestPrepareBackgroundEventsShareRequestID runs a full prepare with a purge
// and asserts the HTTP request log and every background prepare/makeRoom/
// restore event share the same server request_id and uid, and that another
// request's logs are not mixed in.
func TestPrepareBackgroundEventsShareRequestID(t *testing.T) {
	deps, _, _ := newVideoEnv(t, func(up *videoUpstream) {
		up.usage = 990
		up.taskFileID = "df1" // exercise the file_id locate path
		up.set("", folderEntry("f1", "我的视频"), folderEntry("f2", "Pack From Shared"))
		up.set("f1", folderEntry("f3", "临时"))
		up.set("f3",
			fileEntry("old1", "old1.mkv", 60, "2026-10-01T00:00:00Z"),
			fileEntry("old2", "old2.mkv", 20, "2026-10-05T00:00:00Z"),
		)
	})
	logger, h := installLogSink(t, deps.Store)
	deps.Logger = logger
	web := NewMux(deps)

	// A separate request by another user must not appear in this timeline.
	otherRec, _ := postJSON(t, web, "/api/videos/prepare", "2000", `{"share_id":"VOabc123","file_id":"sf2"}`)
	if otherRec.Code == http.StatusAccepted {
		t.Fatal("unexpected second prepare accepted for an unbound user")
	}
	if err := deps.Store.InsertAppLogs(context.Background(), []store.AppLogEntry{
		{TS: time.Now(), UID: 2000, Msg: "other-user-noise", RequestID: "other-req"},
	}); err != nil {
		t.Fatalf("seed other: %v", err)
	}

	job := readyVideoJob(t, web, `{"share_id":"VOabc123","file_id":"sf2"}`)
	if job["state"] != "ready" {
		t.Fatalf("job = %v", job)
	}
	requestID, _ := job["request_id"].(string)
	if requestID == "" {
		t.Fatalf("job did not carry request_id: %v", job)
	}
	flushLogs(t, h)

	items := apiItems(t, web, "/api/logs?request_id="+requestID+"&limit=500", "1000")
	if len(items) == 0 {
		t.Fatalf("no logs for request_id %s", requestID)
	}
	seen := map[string]bool{}
	for _, item := range items {
		if item["request_id"] != requestID {
			t.Fatalf("row with another request_id in timeline: %v", item)
		}
		msg, _ := item["msg"].(string)
		seen[msg] = true
		if msg == "other-user-noise" {
			t.Fatal("another user's log appeared in the timeline")
		}
	}
	for _, want := range []string{
		"request", "video_prepare_start", "make_room_start", "make_room_delete",
		"make_room_ok", "restore_submitted", "restore_located",
		"restore_copy_recorded", "video_job_ready",
	} {
		if !seen[want] {
			t.Fatalf("timeline missing %q; got %v", want, seen)
		}
	}
	// Route and status are attached to the HTTP request row.
	for _, item := range items {
		if item["msg"] != "request" {
			continue
		}
		fields, _ := item["fields"].(map[string]any)
		if fields["route"] != "POST /api/videos/prepare" || fields["status"] != float64(http.StatusAccepted) {
			t.Fatalf("request row = %v", item)
		}
	}
	// Same request_id is not visible to another user.
	if other := apiItems(t, web, "/api/logs?request_id="+requestID, "2000"); len(other) != 0 {
		t.Fatalf("uid 2000 read uid 1000's request timeline: %v", other)
	}
}

// TestShareRestoreBackgroundEventsShareRequestID asserts the background
// registerRestoredCopies goroutine logs under the same request_id and uid as
// the POST /api/share/restore request that started it.
func TestShareRestoreBackgroundEventsShareRequestID(t *testing.T) {
	deps, _, _ := newVideoEnv(t, func(up *videoUpstream) {
		up.taskFileID = "df1"
		up.set("", folderEntry("f1", "我的视频"), folderEntry("f2", "Pack From Shared"))
		up.set("f1", folderEntry("f3", "临时"))
	})
	logger, h := installLogSink(t, deps.Store)
	deps.Logger = logger
	web := NewMux(deps)

	rec, body := postJSON(t, web, "/api/share/restore", "1000", `{"share_id":"VOabc123","file_ids":["sf2"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("restore status=%d body=%v", rec.Code, body)
	}

	// Wait for the detached background goroutine to finish registering the
	// restored copy.
	var requestID string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		flushLogs(t, h)
		rows, err := deps.Store.QueryAppLogs(context.Background(), 1000, store.AppLogFilter{Now: time.Now(), Limit: 500})
		if err != nil {
			t.Fatalf("QueryAppLogs: %v", err)
		}
		requestID = ""
		registered := false
		for _, row := range rows {
			if row.Msg != "request" {
				continue
			}
			if route, _ := row.Fields["route"].(string); route == "POST /api/share/restore" {
				requestID = row.RequestID
			}
		}
		if requestID != "" {
			byReq, err := deps.Store.QueryAppLogs(context.Background(), 1000, store.AppLogFilter{Now: time.Now(), RequestID: requestID, Order: "asc", Limit: 500})
			if err != nil {
				t.Fatalf("query by request: %v", err)
			}
			for _, row := range byReq {
				if row.Msg == "share_restore_registered" {
					registered = true
				}
			}
		}
		if requestID != "" && registered {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if requestID == "" {
		t.Fatal("no POST /api/share/restore request log found")
	}

	items := apiItems(t, web, "/api/logs?request_id="+requestID+"&limit=500", "1000")
	seen := map[string]bool{}
	for _, item := range items {
		if item["request_id"] != requestID {
			t.Fatalf("row with another request_id: %v", item)
		}
		msg, _ := item["msg"].(string)
		seen[msg] = true
	}
	for _, want := range []string{
		"request", "share_restore_start", "share_restore_submitted",
		"share_restore_register_start", "share_restore_registered",
	} {
		if !seen[want] {
			t.Fatalf("share restore timeline missing %q; got %v", want, seen)
		}
	}
	// All rows must belong to uid 1000: the background event carries the same
	// uid (visible via the store query; the API response only exposes fields).
	byReq, err := deps.Store.QueryAppLogs(context.Background(), 1000, store.AppLogFilter{RequestID: requestID, Order: "asc", Limit: 500})
	if err != nil {
		t.Fatalf("store query: %v", err)
	}
	for _, row := range byReq {
		if row.UID != 1000 {
			t.Fatalf("row uid = %d, want 1000: %+v", row.UID, row)
		}
	}
	if other := apiItems(t, web, "/api/logs?request_id="+requestID, "2000"); len(other) != 0 {
		t.Fatalf("uid 2000 read uid 1000's share restore timeline: %v", other)
	}
}
