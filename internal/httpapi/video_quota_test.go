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

// 一次规划多文件批量删除：按累计大小凑够缺口立即截断，不多选后面的文件，
// 文件夹不参与清理。请求顺序与次数可直接用于独立验收。
func TestPreparePlansMultiFileBatchByCumulativeGap(t *testing.T) {
	newFakeQuotaClock(t)
	_, h, up := newVideoEnv(t, func(up *videoUpstream) {
		up.usageLagReads = 0
		queueForQuotaDelete(up, 990)
		up.set("f3",
			fileEntry("old1", "old1.mkv", 20, "2026-10-01T00:00:00Z"),
			folderEntry("keep", "keep"),
			fileEntry("old2", "old2.mkv", 30, "2026-10-05T00:00:00Z"),
			fileEntry("old3", "old3.mkv", 40, "2026-10-06T00:00:00Z"),
		)
	})

	job := readyVideoJob(t, h, `{"share_id":"VOabc123","file_id":"sf2"}`)
	if job["state"] != "ready" || job["file_id"] != "df1" {
		t.Fatalf("job = %v", job)
	}
	if got := up.batchDeletes(); !reflect.DeepEqual(got, [][]string{{"old1", "old2"}}) {
		t.Fatalf("batch deletes = %v, want one batch [old1 old2]", got)
	}
	deleted, _, restores, _ := up.snapshot()
	if !reflect.DeepEqual(deleted, []string{"old1", "old2"}) || restores != 1 {
		t.Fatalf("deleted=%v restores=%d, want old1 then old2 and one restore", deleted, restores)
	}
	rest := up.children("f3")
	if len(rest) != 2 || rest[0]["id"] != "keep" || rest[1]["id"] != "old3" {
		t.Fatalf("临时 = %v, want folder keep and old3 untouched", rest)
	}
	if pack := up.children("f2"); len(pack) != 1 || pack[0]["id"] != "p1" {
		t.Fatalf("Pack From Shared = %v, want p1 untouched", pack)
	}
	assertTrace(t, up,
		"about", "delete", "about", "restore",
	)
}

// 临时不够时继续在同一次规划中取 Pack From Shared，仍按累计大小截断不多选。
func TestPreparePlansOneBatchAcrossTempAndPack(t *testing.T) {
	newFakeQuotaClock(t)
	_, h, up := newVideoEnv(t, func(up *videoUpstream) {
		queueForQuotaDelete(up, 990) // free 10, need 50, gap 40
		up.set("f3",
			fileEntry("old1", "old1.mkv", 20, "2026-10-01T00:00:00Z"),
			fileEntry("old2", "old2.mkv", 10, "2026-10-05T00:00:00Z"),
		)
		up.set("f2",
			fileEntry("p1", "p1.mkv", 5, "2026-09-01T00:00:00Z"),
			fileEntry("p2", "p2.mkv", 30, "2026-09-02T00:00:00Z"),
			fileEntry("p3", "p3.mkv", 100, "2026-09-03T00:00:00Z"),
		)
	})

	job := readyVideoJob(t, h, `{"share_id":"VOabc123","file_id":"sf2"}`)
	if job["state"] != "ready" || job["file_id"] != "df1" {
		t.Fatalf("job = %v", job)
	}
	if got := up.batchDeletes(); !reflect.DeepEqual(got, [][]string{{"old1", "old2", "p1", "p2"}}) {
		t.Fatalf("batch deletes = %v, want temp then pack oldest up to gap", got)
	}
	deleted, _, restores, _ := up.snapshot()
	if !reflect.DeepEqual(deleted, []string{"old1", "old2", "p1", "p2"}) || restores != 1 {
		t.Fatalf("deleted=%v restores=%d, want four planned files and one restore", deleted, restores)
	}
	if rest := up.children("f2"); len(rest) != 1 || rest[0]["id"] != "p3" {
		t.Fatalf("Pack From Shared = %v, want p3 untouched", rest)
	}
	assertTrace(t, up, "about", "delete", "about", "restore")
}

// 第一批中部分文件删除失败：只按实际删除成功的文件和最新配额核算缺口，
// 下一批跳过失败项并按新缺口规划，最终完成转存且不误删。
func TestPrepareReplansSecondBatchAfterPartialDeleteFailure(t *testing.T) {
	newFakeQuotaClock(t)
	_, h, up := newVideoEnv(t, func(up *videoUpstream) {
		queueForQuotaDelete(up, 990) // free 10, need 50, gap 40
		up.set("f3",
			fileEntry("old1", "old1.mkv", 20, "2026-10-01T00:00:00Z"),
			fileEntry("old2", "old2.mkv", 30, "2026-10-05T00:00:00Z"),
			fileEntry("old3", "old3.mkv", 40, "2026-10-06T00:00:00Z"),
		)
		up.deleteFailIDs["old2"] = true
	})

	job := readyVideoJob(t, h, `{"share_id":"VOabc123","file_id":"sf2"}`)
	if job["state"] != "ready" || job["file_id"] != "df1" {
		t.Fatalf("job = %v", job)
	}
	if got := up.batchDeletes(); !reflect.DeepEqual(got, [][]string{{"old1", "old2"}, {"old3"}}) {
		t.Fatalf("batch deletes = %v, want [old1 old2] then [old3]", got)
	}
	deleted, _, restores, _ := up.snapshot()
	if !reflect.DeepEqual(deleted, []string{"old1", "old3"}) || restores != 1 {
		t.Fatalf("deleted=%v restores=%d, want actual successes old1, old3 and one restore", deleted, restores)
	}
	if rest := up.children("f3"); len(rest) != 1 || rest[0]["id"] != "old2" {
		t.Fatalf("临时 = %v, want failed old2 left untouched", rest)
	}
	if pack := up.children("f2"); len(pack) != 1 || pack[0]["id"] != "p1" {
		t.Fatalf("Pack From Shared = %v, want p1 untouched", pack)
	}
	assertTrace(t, up,
		"about", "delete",
		"about", "about", // deleted old1's quota drop, stable -> still short
		"delete",
		"about", // old3 covers the newly computed gap
		"restore",
	)
}

// 上游删除任务报完成但漏删部分文件：按配额实际回落与文件现状核算，下一批
// 按新缺口继续，留下漏删文件而不误判为全部成功。
func TestPrepareReplansAfterSilentPartialDelete(t *testing.T) {
	newFakeQuotaClock(t)
	_, h, up := newVideoEnv(t, func(up *videoUpstream) {
		queueForQuotaDelete(up, 990) // free 10, need 50, gap 40
		up.set("f3",
			fileEntry("old1", "old1.mkv", 20, "2026-10-01T00:00:00Z"),
			fileEntry("old2", "old2.mkv", 30, "2026-10-05T00:00:00Z"),
			fileEntry("old3", "old3.mkv", 40, "2026-10-06T00:00:00Z"),
		)
		up.deleteSkipIDs["old2"] = true
	})

	job := readyVideoJob(t, h, `{"share_id":"VOabc123","file_id":"sf2"}`)
	if job["state"] != "ready" || job["file_id"] != "df1" {
		t.Fatalf("job = %v", job)
	}
	if got := up.batchDeletes(); !reflect.DeepEqual(got, [][]string{{"old1", "old2"}, {"old3"}}) {
		t.Fatalf("batch deletes = %v, want [old1 old2] then [old3]", got)
	}
	deleted, _, restores, _ := up.snapshot()
	if !reflect.DeepEqual(deleted, []string{"old1", "old3"}) || restores != 1 {
		t.Fatalf("deleted=%v restores=%d, want actual successes old1, old3 and one restore", deleted, restores)
	}
	if rest := up.children("f3"); len(rest) != 1 || rest[0]["id"] != "old2" {
		t.Fatalf("临时 = %v, want skipped old2 left untouched", rest)
	}
	assertTrace(t, up,
		"about", "delete",
		"about", "about",
		"delete",
		"about",
		"restore",
	)
}

// 一次批量删除后先读到旧配额，配额随后刷新到足够：不再进入下一批，直接继续
// 转存。
func TestPrepareStopsCleaningWhenDelayedQuotaRefreshShowsEnoughSpace(t *testing.T) {
	newFakeQuotaClock(t)
	_, h, up := newVideoEnv(t, func(up *videoUpstream) {
		up.usageLagReads = 2
		queueForQuotaDelete(up, 990) // free 10, need 50, gap 40
		up.set("f3",
			fileEntry("old1", "old1.mkv", 20, "2026-10-01T00:00:00Z"),
			fileEntry("old2", "old2.mkv", 30, "2026-10-05T00:00:00Z"),
			fileEntry("old3", "old3.mkv", 40, "2026-10-06T00:00:00Z"),
		)
	})

	job := readyVideoJob(t, h, `{"share_id":"VOabc123","file_id":"sf2"}`)
	if job["state"] != "ready" || job["file_id"] != "df1" {
		t.Fatalf("job = %v", job)
	}
	if got := up.batchDeletes(); !reflect.DeepEqual(got, [][]string{{"old1", "old2"}}) {
		t.Fatalf("batch deletes = %v, want one batch [old1 old2]", got)
	}
	deleted, _, restores, _ := up.snapshot()
	if !reflect.DeepEqual(deleted, []string{"old1", "old2"}) || restores != 1 {
		t.Fatalf("deleted=%v restores=%d, want old1 then old2 and one restore", deleted, restores)
	}
	if rest := up.children("f3"); len(rest) != 1 || rest[0]["id"] != "old3" {
		t.Fatalf("临时 = %v, want old3 untouched", rest)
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
	if batches := up.batchDeletes(); len(batches) != 0 {
		t.Fatalf("batch deletes = %v, want none", batches)
	}
	assertTrace(t, up, "about", "restore")
}

// 整批删除任务落定后配额达到等待上限仍未刷新：停止清理，不进入下一批或
// 转存，并报明确的配额超时错误与日志（deleted_ids 记录整批实际删除文件）。
func TestPrepareStopsCleanupAtQuotaWaitLimit(t *testing.T) {
	newFakeQuotaClock(t)
	deps, _, up := newVideoEnv(t, func(up *videoUpstream) {
		up.usageLagReads = 1_000_000
		queueForQuotaDelete(up, 990) // free 10, need 50, gap 40
		up.set("f3",
			fileEntry("old1", "old1.mkv", 20, "2026-10-01T00:00:00Z"),
			fileEntry("old2", "old2.mkv", 30, "2026-10-05T00:00:00Z"),
			fileEntry("old3", "old3.mkv", 40, "2026-10-06T00:00:00Z"),
		)
	})
	logger, logs := installLogSink(t, deps.Store)
	deps.Logger = logger
	web := NewMux(deps)

	job := readyVideoJob(t, web, `{"share_id":"VOabc123","file_id":"sf2"}`)
	if job["state"] != "failed" {
		t.Fatalf("job = %v, want failed", job)
	}
	msg, _ := job["error"].(string)
	for _, want := range []string{"配额未及时更新", "已删除 2 个文件", "task_id=d1"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("error = %q, want %q", msg, want)
		}
	}
	if strings.Contains(msg, "空间不足") {
		t.Fatalf("error = %q, quota lag must not be reported as insufficient space", msg)
	}
	if got := up.batchDeletes(); !reflect.DeepEqual(got, [][]string{{"old1", "old2"}}) {
		t.Fatalf("batch deletes = %v, want one planned batch [old1 old2]", got)
	}
	deleted, _, restores, _ := up.snapshot()
	if !reflect.DeepEqual(deleted, []string{"old1", "old2"}) || restores != 0 {
		t.Fatalf("deleted=%v restores=%d, want planned batch and no restore", deleted, restores)
	}
	if rest := up.children("f3"); len(rest) != 1 || rest[0]["id"] != "old3" {
		t.Fatalf("临时 = %v, want old3 untouched", rest)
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
		"deleted_count":       float64(2),
		"need_bytes":          float64(50),
		"expected_free_bytes": float64(60),
		"free_bytes":          float64(10),
		"last_usage":          float64(990),
		"attempts":            float64(11),
		"stage":               "temp",
	} {
		if fields[key] != want {
			t.Fatalf("quota_settle_timeout field %s = %v, want %v (fields=%v)", key, fields[key], want, fields)
		}
	}
	if ids := fieldStrings(fields["deleted_ids"]); !reflect.DeepEqual(ids, []string{"old1", "old2"}) {
		t.Fatalf("deleted_ids = %v, want [old1 old2]", fields["deleted_ids"])
	}
	if ids := fieldStrings(fields["task_ids"]); !reflect.DeepEqual(ids, []string{"d1"}) {
		t.Fatalf("task_ids = %v, want [d1]", fields["task_ids"])
	}
}

// 第二批必须使用第一轮刷新后的新缺口：首批 a(20)+b(30) 中 b 失败，实际可用 30、
// 缺口 20，后续候选 c(25)、d(100) 时第二批只能选 c，不能按旧缺口 40 把 d 也删掉。
func TestPrepareSecondBatchUsesUpdatedGapAndStopsAtCutoff(t *testing.T) {
	newFakeQuotaClock(t)
	_, h, up := newVideoEnv(t, func(up *videoUpstream) {
		queueForQuotaDelete(up, 990) // free 10, need 50, gap 40
		up.set("f3",
			fileEntry("a", "a.mkv", 20, "2026-10-01T00:00:00Z"),
			fileEntry("b", "b.mkv", 30, "2026-10-02T00:00:00Z"),
			fileEntry("c", "c.mkv", 25, "2026-10-03T00:00:00Z"),
			fileEntry("d", "d.mkv", 100, "2026-10-04T00:00:00Z"),
		)
		up.deleteFailIDs["b"] = true
	})

	job := readyVideoJob(t, h, `{"share_id":"VOabc123","file_id":"sf2"}`)
	if job["state"] != "ready" || job["file_id"] != "df1" {
		t.Fatalf("job = %v", job)
	}
	if got, want := up.batchDeletes(), [][]string{{"a", "b"}, {"c"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("batch deletes = %v, want %v", got, want)
	}
	deleted, _, restores, _ := up.snapshot()
	if !reflect.DeepEqual(deleted, []string{"a", "c"}) || restores != 1 {
		t.Fatalf("deleted=%v restores=%d, want actual successes a, c and one restore", deleted, restores)
	}
	rest := up.children("f3")
	if len(rest) != 2 || rest[0]["id"] != "b" || rest[1]["id"] != "d" {
		t.Fatalf("临时 = %v, want failed b and untouched d", rest)
	}
	assertTrace(t, up,
		"about", "delete",
		"about", "about",
		"delete",
		"about",
		"restore",
	)
}

// 第二轮删除后配额仍有延迟刷新：waitQuotaAfterDelete 必须以第一轮刷新后的
// usage 作为基线，不能把第一轮旧值当成已收敛而误报空间不足。
func TestPrepareSecondBatchWithDelayedQuotaRefreshUsesUpdatedBaseline(t *testing.T) {
	newFakeQuotaClock(t)
	_, h, up := newVideoEnv(t, func(up *videoUpstream) {
		up.usageLagReads = 2
		queueForQuotaDelete(up, 990) // free 10, need 50, gap 40
		up.set("f3",
			fileEntry("a", "a.mkv", 20, "2026-10-01T00:00:00Z"),
			fileEntry("b", "b.mkv", 30, "2026-10-02T00:00:00Z"),
			fileEntry("c", "c.mkv", 25, "2026-10-03T00:00:00Z"),
			fileEntry("d", "d.mkv", 100, "2026-10-04T00:00:00Z"),
		)
		up.deleteFailIDs["b"] = true
	})

	job := readyVideoJob(t, h, `{"share_id":"VOabc123","file_id":"sf2"}`)
	if job["state"] != "ready" || job["file_id"] != "df1" {
		t.Fatalf("job = %v", job)
	}
	if got, want := up.batchDeletes(), [][]string{{"a", "b"}, {"c"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("batch deletes = %v, want %v", got, want)
	}
	deleted, _, restores, _ := up.snapshot()
	if !reflect.DeepEqual(deleted, []string{"a", "c"}) || restores != 1 {
		t.Fatalf("deleted=%v restores=%d, want actual successes a, c and one restore", deleted, restores)
	}
	if rest := up.children("f3"); len(rest) != 2 || rest[0]["id"] != "b" || rest[1]["id"] != "d" {
		t.Fatalf("临时 = %v, want failed b and untouched d", rest)
	}
	assertTrace(t, up,
		"about", "delete",
		"about", "about", "about", "about", // stale, stale, dropped, stable -> still short
		"delete",
		"about", "about", "about", // stale, stale, refreshed -> enough
		"restore",
	)
}

// 删除任务报完成但静默漏删整批文件：超时前必须列举目录核对，错误与日志不能
// 声称已删除仍存在的文件。
func TestPrepareTimeoutReportsActualDeletesAfterSilentSkip(t *testing.T) {
	newFakeQuotaClock(t)
	deps, _, up := newVideoEnv(t, func(up *videoUpstream) {
		queueForQuotaDelete(up, 990) // free 10, need 50, gap 40
		up.set("f3",
			fileEntry("m1", "m1.mkv", 20, "2026-10-01T00:00:00Z"),
			fileEntry("m2", "m2.mkv", 30, "2026-10-02T00:00:00Z"),
			fileEntry("m3", "m3.mkv", 40, "2026-10-03T00:00:00Z"),
		)
		up.deleteSkipIDs["m1"] = true
		up.deleteSkipIDs["m2"] = true
	})
	logger, logs := installLogSink(t, deps.Store)
	deps.Logger = logger
	web := NewMux(deps)

	job := readyVideoJob(t, web, `{"share_id":"VOabc123","file_id":"sf2"}`)
	if job["state"] != "failed" {
		t.Fatalf("job = %v, want failed", job)
	}
	msg, _ := job["error"].(string)
	for _, want := range []string{"配额未及时更新", "已删除 0 个文件", "task_id=d1"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("error = %q, want %q", msg, want)
		}
	}
	if strings.Contains(msg, "已删除 2 个文件") {
		t.Fatalf("error = %q, must not claim silently skipped files were deleted", msg)
	}
	if got := up.batchDeletes(); !reflect.DeepEqual(got, [][]string{{"m1", "m2"}}) {
		t.Fatalf("batch deletes = %v, want one batch [m1 m2]", got)
	}
	deleted, _, restores, _ := up.snapshot()
	if len(deleted) != 0 || restores != 0 {
		t.Fatalf("deleted=%v restores=%d, want no actual deletion and no restore", deleted, restores)
	}
	if rest := up.children("f3"); len(rest) != 3 || rest[0]["id"] != "m1" || rest[1]["id"] != "m2" || rest[2]["id"] != "m3" {
		t.Fatalf("临时 = %v, want m1,m2,m3 still present", rest)
	}
	counts := up.requestCounts()
	if counts["about"] != 12 || counts["delete"] != 1 || counts["restore"] != 0 {
		t.Fatalf("request counts = %v, want about=12 delete=1 restore=0", counts)
	}

	requestID, _ := job["request_id"].(string)
	if requestID == "" {
		t.Fatalf("job did not carry request_id: %v", job)
	}
	flushLogs(t, logs)
	items := apiItems(t, web, "/api/logs?request_id="+requestID+"&limit=500", "1000")
	var timeoutRow map[string]any
	for _, item := range items {
		if item["msg"] == "make_room_delete" {
			t.Fatalf("make_room_delete logged for silently skipped file: %v", item)
		}
		if item["msg"] == "quota_settle_timeout" {
			timeoutRow = item
		}
	}
	if timeoutRow == nil {
		t.Fatalf("missing quota_settle_timeout in logs: %v", items)
	}
	fields, _ := timeoutRow["fields"].(map[string]any)
	for key, want := range map[string]any{
		"account_id":          testAccountID(1000),
		"deleted_count":       float64(0),
		"need_bytes":          float64(50),
		"expected_free_bytes": float64(10),
		"free_bytes":          float64(10),
		"last_usage":          float64(990),
		"attempts":            float64(11),
		"stage":               "temp",
	} {
		if fields[key] != want {
			t.Fatalf("quota_settle_timeout field %s = %v, want %v (fields=%v)", key, fields[key], want, fields)
		}
	}
	if ids := fieldStrings(fields["deleted_ids"]); len(ids) != 0 {
		t.Fatalf("deleted_ids = %v, want empty", fields["deleted_ids"])
	}
	if ids := fieldStrings(fields["task_ids"]); !reflect.DeepEqual(ids, []string{"d1"}) {
		t.Fatalf("task_ids = %v, want [d1]", fields["task_ids"])
	}
}
