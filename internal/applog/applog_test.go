package applog

import (
	"bytes"
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"fnos-pikpak/internal/fnos"
	"fnos-pikpak/internal/store"
)

func openTestStore(t *testing.T) *store.Store {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "pikpak.db"), filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestHandlerFansOutToStderrAndSanitizedStore(t *testing.T) {
	st := openTestStore(t)
	var base bytes.Buffer
	baseHandler := slog.NewJSONHandler(&base, nil)
	h := NewHandler(st, baseHandler)
	logger := slog.New(h)

	ctx := fnos.WithIdentityContext(context.Background(), fnos.Identity{UID: 1000})
	ctx = WithRequestID(ctx, "req-123")
	logger.InfoContext(ctx, "video_prepare_start",
		"uid", 1000,
		"task_id", "task-1",
		"token", "raw-secret-token",
		"url", "https://cdn.example/file.mp4?t=signed",
		"unknown", "drop-me",
	)
	if err := h.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	// The stderr JSON line is unchanged (the launcher still writes app.log).
	if !strings.Contains(base.String(), `"video_prepare_start"`) {
		t.Fatalf("base handler did not receive record: %s", base.String())
	}

	rows, err := st.QueryAppLogs(ctx, 1000, store.AppLogFilter{RequestID: "req-123", Now: time.Now()})
	if err != nil {
		t.Fatalf("QueryAppLogs: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %+v", rows)
	}
	row := rows[0]
	if row.UID != 1000 || row.Msg != "video_prepare_start" || row.RequestID != "req-123" {
		t.Fatalf("row = %+v", row)
	}
	if row.Fields["task_id"] != "task-1" {
		t.Fatalf("task_id = %v", row.Fields["task_id"])
	}
	if row.Fields["token"] != "<redacted>" {
		t.Fatalf("token = %v", row.Fields["token"])
	}
	if row.Fields["url"] != "https://cdn.example/file.mp4" {
		t.Fatalf("url = %v", row.Fields["url"])
	}
	if _, ok := row.Fields["unknown"]; ok {
		t.Fatal("unknown field was persisted")
	}
	if _, ok := row.Fields["uid"]; ok {
		t.Fatal("uid duplicated in fields")
	}
}

func TestHandlerFallsBackToContextIdentityAndRequestID(t *testing.T) {
	st := openTestStore(t)
	h := NewHandler(st, slog.NewJSONHandler(&bytes.Buffer{}, nil))
	defer h.Close()
	logger := slog.New(h)

	ctx := fnos.WithIdentityContext(context.Background(), fnos.Identity{UID: 2000})
	ctx = WithRequestID(ctx, "ctx-request")
	ctx, cancel := context.WithCancel(ctx)
	cancel() // a finished HTTP request must not suppress its detached background events

	bg := DetachForBackground(ctx)
	if RequestIDFrom(bg) != "ctx-request" {
		t.Fatalf("DetachForBackground lost request_id: %q", RequestIDFrom(bg))
	}
	if id, ok := fnos.IdentityFrom(bg); !ok || id.UID != 2000 {
		t.Fatalf("DetachForBackground lost identity: %+v ok=%v", id, ok)
	}
	logger.WarnContext(bg, "background_event", "stage", "after-return")
	if err := h.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	rows, err := st.QueryAppLogs(context.Background(), 2000, store.AppLogFilter{RequestID: "ctx-request", Now: time.Now()})
	if err != nil {
		t.Fatalf("QueryAppLogs: %v", err)
	}
	if len(rows) != 1 || rows[0].UID != 2000 || rows[0].RequestID != "ctx-request" || rows[0].Level != "WARN" {
		t.Fatalf("rows = %+v", rows)
	}

	// Another user must not see it.
	other, err := st.QueryAppLogs(context.Background(), 1000, store.AppLogFilter{RequestID: "ctx-request", Now: time.Now()})
	if err != nil || len(other) != 0 {
		t.Fatalf("other uid rows = %+v err=%v", other, err)
	}
}

func TestHandlerCloseFlushesTailAndIsIdempotent(t *testing.T) {
	st := openTestStore(t)
	h := NewHandler(st, slog.NewJSONHandler(&bytes.Buffer{}, nil))
	logger := slog.New(h)
	ctx := fnos.WithIdentityContext(context.Background(), fnos.Identity{UID: 1000})

	for i := 0; i < 5; i++ {
		logger.InfoContext(ctx, "tail_event", "count", i)
	}
	if err := h.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := h.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	// Logging after Close must not panic or block.
	logger.InfoContext(ctx, "after_close")

	rows, err := st.QueryAppLogs(context.Background(), 1000, store.AppLogFilter{Now: time.Now()})
	if err != nil {
		t.Fatalf("QueryAppLogs: %v", err)
	}
	if len(rows) != 5 {
		t.Fatalf("rows after Close = %d, want 5: %+v", len(rows), rows)
	}
}

func TestHandlerNeverBlocksWhenQueueIsFull(t *testing.T) {
	// No store means the writer goroutine does not run, but the queue still
	// fills; enqueue must drop instead of blocking the caller.
	h := NewHandler(nil, slog.NewJSONHandler(&bytes.Buffer{}, nil))
	logger := slog.New(h)
	done := make(chan struct{})
	go func() {
		for i := 0; i < queueCapacity*3; i++ {
			logger.Info("flood", "i", i)
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("logging blocked on a full queue")
	}
	_ = h.Close()
}

func TestHandlerConcurrentWritesDoNotRaceOrBlock(t *testing.T) {
	st := openTestStore(t)
	h := NewHandler(st, slog.NewJSONHandler(&bytes.Buffer{}, nil))
	logger := slog.New(h)
	ctx := fnos.WithIdentityContext(context.Background(), fnos.Identity{UID: 1000})
	var wg sync.WaitGroup
	for g := 0; g < 50; g++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			for i := 0; i < 4; i++ {
				logger.InfoContext(ctx, "concurrent_event", "count", n*4+i)
			}
		}(g)
	}
	wg.Wait()
	if err := h.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	rows, err := st.QueryAppLogs(context.Background(), 1000, store.AppLogFilter{Now: time.Now(), Limit: 500})
	if err != nil {
		t.Fatalf("QueryAppLogs: %v", err)
	}
	if len(rows) != 200 {
		t.Fatalf("rows = %d, want 200", len(rows))
	}
	if err := h.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}
