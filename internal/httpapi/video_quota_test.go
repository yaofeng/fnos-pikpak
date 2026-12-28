package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeQuotaClock drives quota polling without wall-clock sleeps while the test
// still asserts on the real mock request sequence.
type fakeQuotaClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeQuotaClock(t *testing.T) *fakeQuotaClock {
	t.Helper()
	oldNow, oldSleep := quotaNow, quotaSleep
	fc := &fakeQuotaClock{now: time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)}
	quotaNow = func() time.Time {
		fc.mu.Lock()
		defer fc.mu.Unlock()
		return fc.now
	}
	quotaSleep = func(ctx context.Context, d time.Duration) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		fc.mu.Lock()
		fc.now = fc.now.Add(d)
		fc.mu.Unlock()
		return nil
	}
	t.Cleanup(func() {
		quotaNow, quotaSleep = oldNow, oldSleep
	})
	return fc
}

func queueForQuotaDelete(up *videoUpstream, usage int64) {
	up.usage = usage
	up.taskFileID = "df1"
	up.set("", folderEntry("f1", "我的视频"), folderEntry("f2", "Pack From Shared"))
	up.set("f1", folderEntry("f3", "临时"))
	up.set("f3",
		fileEntry("old1", "old1.mkv", 60, "2026-10-01T00:00:00Z"),
		fileEntry("old2", "old2.mkv", 20, "2026-10-05T00:00:00Z"),
	)
	up.set("f2", fileEntry("p1", "p1.mkv", 80, "2026-10-02T00:00:00Z"))
}

func assertTrace(t *testing.T, up *videoUpstream, want ...string) {
	t.Helper()
	got := up.trace()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("request trace = %v, want %v", got, want)
	}
	counts := up.requestCounts()
	for _, name := range []string{"about", "delete", "restore"} {
		wantCount := 0
		for _, w := range want {
			if w == name {
				wantCount++
			}
		}
		if counts[name] != wantCount {
			t.Fatalf("%s count = %d, want %d (trace %v)", name, counts[name], wantCount, got)
		}
	}
}

func fieldStrings(v any) []string {
	switch x := v.(type) {
	case []string:
		return x
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			out = append(out, fmt.Sprint(item))
		}
		return out
	case string:
		var out []string
		if err := json.Unmarshal([]byte(x), &out); err == nil {
			return out
		}
		return []string{x}
	default:
		return nil
	}
}

// 删除后先读到旧配额，配额随后刷新到足够：只删第一个文件就停止清理并继续
// 转存。请求顺序与次数可直接用于独立验收。
func TestPrepareStopsCleaningWhenDelayedQuotaRefreshShowsEnoughSpace(t *testing.T) {
	newFakeQuotaClock(t)
	_, h, up := newVideoEnv(t, func(up *videoUpstream) {
		up.usageLagReads = 2
		queueForQuotaDelete(up, 990)
	})

	job := readyVideoJob(t, h, `{"share_id":"VOabc123","file_id":"sf2"}`)
	if job["state"] != "ready" || job["file_id"] != "df1" {
		t.Fatalf("job = %v", job)
	}
	deleted, _, restores, _ := up.snapshot()
	if len(deleted) != 1 || deleted[0] != "old1" {
		t.Fatalf("deleted = %v, want only old1", deleted)
	}
	if restores != 1 {
		t.Fatalf("restores = %d, want 1", restores)
	}
	if pack := up.children("f2"); len(pack) != 1 || pack[0]["id"] != "p1" {
		t.Fatalf("Pack From Shared = %v, want p1 untouched", pack)
	}
	assertTrace(t, up,
		"about", "delete",
		"about", "about", "about", // stale, stale, then the refreshed quota fits
		"restore",
	)
}

// 一开始配额就足够：不发删除请求，直接继续转存。
func TestPrepareSkipsCleanupWhenQuotaAlreadyFits(t *testing.T) {
	newFakeQuotaClock(t)
	_, h, up := newVideoEnv(t, func(up *videoUpstream) {
		queueForQuotaDelete(up, 900)
	})

	job := readyVideoJob(t, h, `{"share_id":"VOabc123","file_id":"sf2"}`)
	if job["state"] != "ready" || job["file_id"] != "df1" {
		t.Fatalf("job = %v", job)
	}
	if deleted, _, restores, _ := up.snapshot(); len(deleted) != 0 || restores != 1 {
		t.Fatalf("deleted=%v restores=%d, want no cleanup and one restore", deleted, restores)
	}
	assertTrace(t, up, "about", "restore")
}

// 删除后配额更新已体现但仍不够：等连续两次读取确认稳定后继续删下一个，
// 不退化成超时，也不在配额未确认时连续删除。
func TestPrepareResumesCleanupAfterQuotaSettlesStillShort(t *testing.T) {
	newFakeQuotaClock(t)
	_, h, up := newVideoEnv(t, func(up *videoUpstream) {
		up.usageLagReads = 1
		queueForQuotaDelete(up, 995)
		up.set("f3",
			fileEntry("old1", "old1.mkv", 20, "2026-10-01T00:00:00Z"),
			fileEntry("old2", "old2.mkv", 60, "2026-10-05T00:00:00Z"),
			fileEntry("old3", "old3.mkv", 10, "2026-10-06T00:00:00Z"),
		)
	})

	job := readyVideoJob(t, h, `{"share_id":"VOabc123","file_id":"sf2"}`)
	if job["state"] != "ready" || job["file_id"] != "df1" {
		t.Fatalf("job = %v", job)
	}
	deleted, _, restores, _ := up.snapshot()
	if !reflect.DeepEqual(deleted, []string{"old1", "old2"}) || restores != 1 {
		t.Fatalf("deleted=%v restores=%d, want old1 then old2 and one restore", deleted, restores)
	}
	if rest := up.children("f3"); len(rest) != 1 || rest[0]["id"] != "old3" {
		t.Fatalf("临时 = %v, want old3 untouched", rest)
	}
	assertTrace(t, up,
		"about", "delete",
		"about", "about", "about", // stale, dropped, stable -> still short
		"delete",
		"about", "about", // stale, refreshed -> enough
		"restore",
	)
}

// 配额达到等待上限仍未刷新：停止清理，不继续删除或进入转存，并报明确的
// 配额超时错误与日志。
func TestPrepareStopsCleanupAtQuotaWaitLimit(t *testing.T) {
	newFakeQuotaClock(t)
	deps, _, up := newVideoEnv(t, func(up *videoUpstream) {
		up.usageLagReads = 1_000_000
		queueForQuotaDelete(up, 990)
	})
	logger, logs := installLogSink(t, deps.Store)
	deps.Logger = logger
	web := NewMux(deps)

	job := readyVideoJob(t, web, `{"share_id":"VOabc123","file_id":"sf2"}`)
	if job["state"] != "failed" {
		t.Fatalf("job = %v, want failed", job)
	}
	msg, _ := job["error"].(string)
	for _, want := range []string{"配额未及时更新", "已删除 1 个文件", "task_id=d1"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("error = %q, want %q", msg, want)
		}
	}
	if strings.Contains(msg, "空间不足") {
		t.Fatalf("error = %q, quota lag must not be reported as insufficient space", msg)
	}
	deleted, _, restores, _ := up.snapshot()
	if !reflect.DeepEqual(deleted, []string{"old1"}) || restores != 0 {
		t.Fatalf("deleted=%v restores=%d, want only old1 and no restore", deleted, restores)
	}
	if rest := up.children("f3"); len(rest) != 1 || rest[0]["id"] != "old2" {
		t.Fatalf("临时 = %v, want old2 untouched", rest)
	}
	if pack := up.children("f2"); len(pack) != 1 || pack[0]["id"] != "p1" {
		t.Fatalf("Pack From Shared = %v, want p1 untouched", pack)
	}

	trace := up.trace()
	if len(trace) < 2 || trace[0] != "about" || trace[1] != "delete" {
		t.Fatalf("request trace prefix = %v, want about then delete", trace)
	}
	counts := up.requestCounts()
	if counts["delete"] != 1 || counts["restore"] != 0 {
		t.Fatalf("request counts = %v, want delete=1 restore=0", counts)
	}
	if counts["about"] != 12 {
		t.Fatalf("about count = %d, want 1 initial + 11 timeout reads (trace %v)", counts["about"], trace)
	}
	for _, name := range trace[2:] {
		if name != "about" {
			t.Fatalf("request after the first delete = %v, want only quota reads", trace[2:])
		}
	}

	requestID, _ := job["request_id"].(string)
	if requestID == "" {
		t.Fatalf("job did not carry request_id: %v", job)
	}
	flushLogs(t, logs)
	items := apiItems(t, web, "/api/logs?request_id="+requestID+"&limit=500", "1000")
	var timeoutRow map[string]any
	for _, item := range items {
		if item["msg"] == "quota_settle_timeout" {
			timeoutRow = item
			break
		}
	}
	if timeoutRow == nil {
		t.Fatalf("missing quota_settle_timeout in logs: %v", items)
	}
	fields, _ := timeoutRow["fields"].(map[string]any)
	for key, want := range map[string]any{
		"account_id":          testAccountID(1000),
		"deleted_count":       float64(1),
		"need_bytes":          float64(50),
		"expected_free_bytes": float64(70),
		"free_bytes":          float64(10),
		"last_usage":          float64(990),
		"attempts":            float64(11),
		"stage":               "temp",
	} {
		if fields[key] != want {
			t.Fatalf("quota_settle_timeout field %s = %v, want %v (fields=%v)", key, fields[key], want, fields)
		}
	}
	if ids := fieldStrings(fields["deleted_ids"]); !reflect.DeepEqual(ids, []string{"old1"}) {
		t.Fatalf("deleted_ids = %v, want [old1]", fields["deleted_ids"])
	}
	if ids := fieldStrings(fields["task_ids"]); !reflect.DeepEqual(ids, []string{"d1"}) {
		t.Fatalf("task_ids = %v, want [d1]", fields["task_ids"])
	}
}
