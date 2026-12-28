package httpapi

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"fnos-pikpak/internal/pikpak"
	"fnos-pikpak/internal/store"
)

func setRestoreLocateBudget(t *testing.T, timeout, interval time.Duration) {
	t.Helper()
	oldTimeout, oldInterval := restoreLocateTimeout, restoreLocateInterval
	restoreLocateTimeout, restoreLocateInterval = timeout, interval
	t.Cleanup(func() {
		restoreLocateTimeout, restoreLocateInterval = oldTimeout, oldInterval
	})
}

// restartedVideoDeps keeps the SQLite store but drops every in-memory cache
// and session, the way a process restart does.
func restartedVideoDeps(deps Deps, up *videoUpstream) Deps {
	next := deps
	next.Sessions = pikpak.NewSessionStore(deps.Store, pikpak.NewClient(pikpak.ClientOptions{
		BaseUser: up.url, BaseDrive: up.url,
	}))
	next.Accounts = nil
	next.Links = nil
	next.ShareSessions = newShareSessions()
	next.ShareCache = nil
	next.Thumbs = nil
	next.Videos = newVideoJobs()
	next.PathCache = nil
	return next
}

// The production failure shape: /share/restore returns success with an empty
// task_id, and the restored file is only visible in the third directory
// listing. 完整播放 must not call the task API, must recover the copy from the
// original snapshot, and must send exactly one restore POST.
func TestPrepareConfirmsReleaseEmptyTaskIDShapeAfterDelayedVisibility(t *testing.T) {
	setRestoreLocateBudget(t, 2*time.Second, 10*time.Millisecond)
	deps, _, up := newVideoEnv(t, func(up *videoUpstream) {
		up.restoreTaskID = ""
		up.restoreParent = "f2"
		up.restoreDelayRounds = 2
		up.set("", folderEntry("f1", "我的视频"), folderEntry("f2", packFromSharedName))
		up.set("f1", folderEntry("f3", "临时"))
		up.set("f2")
	})
	logger, sink := installLogSink(t, deps.Store)
	deps.Logger = logger
	web := NewMux(deps)

	job := readyVideoJob(t, web, `{"share_id":"VOabc123","file_id":"sf2"}`)
	if job["state"] != "ready" {
		t.Fatalf("job = %v", job)
	}
	if job["file_id"] != "df1" || job["account_id"] != testAccountID(1000) {
		t.Fatalf("result = %v, want df1 on the bound account", job)
	}
	if _, _, restores, _ := up.snapshot(); restores != 1 {
		t.Fatalf("restores = %d, want exactly 1", restores)
	}
	if calls := up.taskCallsCount(); calls != 0 {
		t.Fatalf("task API calls = %d, want 0 for an empty task_id", calls)
	}
	rel, ok := relationOf(t, deps, "VOabc123", "sf2")
	if !ok || rel.CopyID != "df1" {
		t.Fatalf("relation = %+v ok=%v", rel, ok)
	}
	if _, err := deps.Store.GetRestoreAttempt(context.Background(), 1000, "VOabc123", "sf2"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("pending attempt after confirm = %v, want ErrNotFound", err)
	}

	flushLogs(t, sink)
	items := apiItems(t, web, "/api/logs?limit=500", "1000")
	var submitted, located map[string]any
	for _, item := range items {
		switch item["msg"] {
		case "restore_submitted":
			submitted = item
		case "restore_located":
			located = item
		}
	}
	if submitted == nil || located == nil {
		t.Fatalf("missing restore logs: submitted=%v located=%v", submitted, located)
	}
	sf, _ := submitted["fields"].(map[string]any)
	if sf["has_task_id"] != false {
		t.Fatalf("restore_submitted fields = %v, want has_task_id=false", sf)
	}
	lf, _ := located["fields"].(map[string]any)
	if lf["has_task_id"] != false || lf["rounds"] != float64(3) || lf["candidates"] != float64(1) {
		t.Fatalf("restore_located fields = %v, want has_task_id=false rounds=3 candidates=1", lf)
	}
}

// When the copy never becomes visible, the attempt stays pending and a retry
// does no cleanup and no second restore POST. It resumes against the saved
// snapshot after a restart and succeeds once the file finally appears.
func TestPrepareKeepsPendingAndResumesAfterRestartWithoutResubmitting(t *testing.T) {
	setRestoreLocateBudget(t, 60*time.Millisecond, 10*time.Millisecond)
	deps, h, up := newVideoEnv(t, func(up *videoUpstream) {
		up.restoreTaskID = ""
		up.restoreNothing = true
		up.restoreParent = "f2"
		up.set("", folderEntry("f1", "我的视频"), folderEntry("f2", packFromSharedName))
		up.set("f1", folderEntry("f3", "临时"))
		up.set("f2")
	})

	job := readyVideoJob(t, h, `{"share_id":"VOabc123","file_id":"sf2"}`)
	if job["state"] != "failed" {
		t.Fatalf("job = %v, want failed while unconfirmed", job)
	}
	msg, _ := job["error"].(string)
	if !strings.Contains(msg, "转存结果暂未确认") {
		t.Fatalf("error = %q", msg)
	}
	if _, _, restores, _ := up.snapshot(); restores != 1 {
		t.Fatalf("restores = %d, want 1", restores)
	}
	if rel, ok := relationOf(t, deps, "VOabc123", "sf2"); ok {
		t.Fatalf("relation written without a confirmed copy: %+v", rel)
	}
	attempt, err := deps.Store.GetRestoreAttempt(context.Background(), 1000, "VOabc123", "sf2")
	if err != nil {
		t.Fatalf("pending attempt: %v", err)
	}
	if attempt.TaskID != "" || attempt.AccountID != testAccountID(1000) ||
		attempt.ShareFileName != "new.mp4" || attempt.Size != 50 || len(attempt.BeforePack) != 0 {
		t.Fatalf("pending attempt = %+v", attempt)
	}

	// A retry before the file exists must use the pending row only: no
	// makeRoom quota read, no directory snapshot, no restore POST.
	_, _, _, aboutBefore := up.snapshot()
	if _, err := prepareVideo(context.Background(), deps, 1000,
		videoPrepareRequest{ShareID: "VOabc123", FileID: "sf2"}); !errors.Is(err, errRestoreUnconfirmed) {
		t.Fatalf("retry err = %v, want errRestoreUnconfirmed", err)
	}
	if _, _, restores, aboutAfter := up.snapshot(); restores != 1 || aboutAfter != aboutBefore {
		t.Fatalf("retry restores=%d aboutCalls=%d (was %d), want no submit/cleanup", restores, aboutAfter, aboutBefore)
	}

	// Simulate a process restart: new in-memory sessions/jobs, same SQLite
	// store. The share tab's in-memory session is gone; the pending journal
	// alone must still let the retry locate the file against its original
	// snapshot and never issue another POST.
	up.mu.Lock()
	up.restoreNothing = false
	up.folders["f2"] = append(up.folders["f2"], fileEntry("df1", "new.mp4", 50, "2026-11-20T10:00:00Z"))
	up.mu.Unlock()
	restarted := restartedVideoDeps(deps, up)
	web := NewMux(restarted)
	job = readyVideoJob(t, web, `{"share_id":"VOabc123","file_id":"sf2"}`)
	if job["state"] != "ready" {
		t.Fatalf("restart retry job = %v", job)
	}
	if job["file_id"] != "df1" {
		t.Fatalf("file_id = %v", job["file_id"])
	}
	if _, _, restores, _ := up.snapshot(); restores != 1 {
		t.Fatalf("restores after restart retry = %d, want 1", restores)
	}
	if rel, ok := relationOf(t, deps, "VOabc123", "sf2"); !ok || rel.CopyID != "df1" {
		t.Fatalf("relation = %+v ok=%v", rel, ok)
	}
	if _, err := deps.Store.GetRestoreAttempt(context.Background(), 1000, "VOabc123", "sf2"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("pending attempt after restart confirm = %v, want ErrNotFound", err)
	}
}

// A restore whose response is lost still created its copy upstream. The
// persisted attempt and original snapshot let the same prepare confirm it
// read-only, with exactly one POST.
func TestPrepareConfirmsAfterLostRestoreResponse(t *testing.T) {
	setRestoreLocateBudget(t, 2*time.Second, 10*time.Millisecond)
	deps, _, up := newVideoEnv(t, func(up *videoUpstream) {
		up.restoreDropResponse = true
		up.restoreParent = "f2"
		up.set("", folderEntry("f1", "我的视频"), folderEntry("f2", packFromSharedName))
		up.set("f1", folderEntry("f3", "临时"))
		up.set("f2")
	})

	job := readyVideoJob(t, NewMux(deps), `{"share_id":"VOabc123","file_id":"sf2"}`)
	if job["state"] != "ready" {
		t.Fatalf("job = %v", job)
	}
	if job["file_id"] != "df1" {
		t.Fatalf("file_id = %v, want df1", job["file_id"])
	}
	if _, _, restores, _ := up.snapshot(); restores != 1 {
		t.Fatalf("restores = %d, want 1", restores)
	}
	if calls := up.taskCallsCount(); calls != 0 {
		t.Fatalf("task API calls = %d, want 0", calls)
	}
	if rel, ok := relationOf(t, deps, "VOabc123", "sf2"); !ok || rel.CopyID != "df1" {
		t.Fatalf("relation = %+v ok=%v", rel, ok)
	}
	if _, err := deps.Store.GetRestoreAttempt(context.Background(), 1000, "VOabc123", "sf2"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("pending attempt after confirm = %v, want ErrNotFound", err)
	}
}

// Two new files matching name+size, or one new file with another name, are
// never guessed into a relation. The attempt stays pending and no second POST
// is sent.
func TestPrepareDoesNotRegisterAmbiguousOrUnrelatedCandidates(t *testing.T) {
	t.Run("multiple candidates", func(t *testing.T) {
		setRestoreLocateBudget(t, 50*time.Millisecond, 10*time.Millisecond)
		deps, _, up := newVideoEnv(t, func(up *videoUpstream) {
			up.restoreTaskID = ""
			up.restoreParent = "f2"
			up.restoredList = []map[string]any{
				fileEntry("df1", "new.mp4", 50, "2026-11-20T10:00:00Z"),
				fileEntry("df2", "new.mp4", 50, "2026-11-20T10:00:01Z"),
			}
			up.set("", folderEntry("f1", "我的视频"), folderEntry("f2", packFromSharedName))
			up.set("f1", folderEntry("f3", "临时"))
			up.set("f2")
		})
		_, err := prepareVideo(context.Background(), deps, 1000,
			videoPrepareRequest{ShareID: "VOabc123", FileID: "sf2"})
		if !errors.Is(err, errRestoreUnconfirmed) {
			t.Fatalf("err = %v, want errRestoreUnconfirmed", err)
		}
		if rel, ok := relationOf(t, deps, "VOabc123", "sf2"); ok {
			t.Fatalf("ambiguous candidates registered: %+v", rel)
		}
		if _, _, restores, _ := up.snapshot(); restores != 1 {
			t.Fatalf("restores = %d, want 1", restores)
		}
		if _, err := deps.Store.GetRestoreAttempt(context.Background(), 1000, "VOabc123", "sf2"); err != nil {
			t.Fatalf("pending attempt dropped on ambiguity: %v", err)
		}
	})

	t.Run("wrong name", func(t *testing.T) {
		setRestoreLocateBudget(t, 50*time.Millisecond, 10*time.Millisecond)
		deps, _, up := newVideoEnv(t, func(up *videoUpstream) {
			up.restoreTaskID = ""
			up.restoreParent = "f2"
			up.restored = fileEntry("df1", "other.mp4", 50, "2026-11-20T10:00:00Z")
			up.set("", folderEntry("f1", "我的视频"), folderEntry("f2", packFromSharedName))
			up.set("f1", folderEntry("f3", "临时"))
			up.set("f2")
		})
		_, err := prepareVideo(context.Background(), deps, 1000,
			videoPrepareRequest{ShareID: "VOabc123", FileID: "sf2"})
		if !errors.Is(err, errRestoreUnconfirmed) {
			t.Fatalf("err = %v, want errRestoreUnconfirmed", err)
		}
		if rel, ok := relationOf(t, deps, "VOabc123", "sf2"); ok {
			t.Fatalf("unrelated new file registered: %+v", rel)
		}
		if _, _, restores, _ := up.snapshot(); restores != 1 {
			t.Fatalf("restores = %d, want 1", restores)
		}
	})
}
