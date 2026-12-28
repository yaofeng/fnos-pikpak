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

// seedRelation records the share file's current copy, the way an earlier
// 完整播放 would have.
func seedRelation(t *testing.T, deps Deps, shareID, fileID, accountID, copyID string) {
	t.Helper()
	if err := deps.Store.PutShareFileCopy(t.Context(), 1000, store.ShareFileCopy{
		ShareID: shareID, FileID: fileID, AccountID: accountID, CopyID: copyID,
		Name: "new.mp4", Owner: "张三",
	}); err != nil {
		t.Fatalf("seed relation: %v", err)
	}
}

func relationOf(t *testing.T, deps Deps, shareID, fileID string) (store.ShareFileCopy, bool) {
	t.Helper()
	rel, err := deps.Store.GetShareFileCopy(t.Context(), 1000, shareID, fileID)
	if err == store.ErrNotFound {
		return store.ShareFileCopy{}, false
	}
	if err != nil {
		t.Fatalf("relation: %v", err)
	}
	return rel, true
}

// 完整播放 reuses the relation's copy without listing the drive at all.
func TestPrepareReusesCopyFromRelation(t *testing.T) {
	deps, h, up := newVideoEnv(t, func(up *videoUpstream) {
		up.set("", fileEntry("df1", "new.mp4", 50, "2026-11-20T10:00:00Z"))
	})
	seedRelation(t, deps, "VOabc123", "sf2", testAccountID(1000), "df1")

	job := readyVideoJob(t, h, `{"share_id":"VOabc123","file_id":"sf2"}`)
	if job["state"] != "ready" {
		t.Fatalf("job = %v", job)
	}
	if job["file_id"] != "df1" {
		t.Fatalf("file_id = %v", job["file_id"])
	}
	if _, _, restores, calls := up.snapshot(); restores != 0 || calls != 0 {
		t.Fatalf("restores=%d aboutCalls=%d, want the relation reused", restores, calls)
	}
}

// A relation whose copy is gone is dropped and the video is restored once.
func TestPrepareDeletesStaleRelationAndRestores(t *testing.T) {
	deps, h, up := newVideoEnv(t, func(up *videoUpstream) {
		up.detailStatus["df-old"] = 404
	})
	seedRelation(t, deps, "VOabc123", "sf2", testAccountID(1000), "df-old")

	job := readyVideoJob(t, h, `{"share_id":"VOabc123","file_id":"sf2"}`)
	if job["state"] != "ready" {
		t.Fatalf("job = %v", job)
	}
	if _, _, restores, _ := up.snapshot(); restores != 1 {
		t.Fatalf("restores = %d, want 1", restores)
	}
	rel, ok := relationOf(t, deps, "VOabc123", "sf2")
	if !ok || rel.CopyID != "df1" {
		t.Fatalf("relation = %+v ok=%v, want the new copy", rel, ok)
	}
}

// A copy in the trash is restored from the trash, not re-restored from the
// share: the relation survives a trip through the recycle bin.
func TestPrepareUntrashesTrashedCopy(t *testing.T) {
	deps, h, up := newVideoEnv(t, func(up *videoUpstream) {
		item := fileEntry("df1", "new.mp4", 50, "2026-11-20T10:00:00Z")
		item["trashed"] = true
		up.set("", item)
	})
	seedRelation(t, deps, "VOabc123", "sf2", testAccountID(1000), "df1")

	job := readyVideoJob(t, h, `{"share_id":"VOabc123","file_id":"sf2"}`)
	if job["state"] != "ready" {
		t.Fatalf("job = %v", job)
	}
	if _, _, restores, _ := up.snapshot(); restores != 0 {
		t.Fatalf("restores = %d, want 0", restores)
	}
	if got := up.untrashed; len(got) != 1 || got[0] != "df1" {
		t.Fatalf("untrashed = %v", got)
	}
	if _, ok := relationOf(t, deps, "VOabc123", "sf2"); !ok {
		t.Fatal("relation dropped on untrash")
	}
}

// FileDetail answers 404 for a trashed row on some drives; the trash listing
// is what proves it is recoverable.
func TestPrepareUntrashesCopyFoundInTrashAfter404(t *testing.T) {
	deps, h, up := newVideoEnv(t, func(up *videoUpstream) {
		up.detailStatus["df1"] = 404
		up.trash = []map[string]any{fileEntry("df1", "new.mp4", 50, "2026-11-20T10:00:00Z")}
		up.trash[0]["trashed"] = true
	})
	seedRelation(t, deps, "VOabc123", "sf2", testAccountID(1000), "df1")

	job := readyVideoJob(t, h, `{"share_id":"VOabc123","file_id":"sf2"}`)
	if job["state"] != "ready" {
		t.Fatalf("job = %v", job)
	}
	if _, _, restores, _ := up.snapshot(); restores != 0 {
		t.Fatalf("restores = %d, want 0", restores)
	}
	if got := up.untrashed; len(got) != 1 || got[0] != "df1" {
		t.Fatalf("untrashed = %v", got)
	}
	if _, ok := relationOf(t, deps, "VOabc123", "sf2"); !ok {
		t.Fatal("relation dropped after a trash hit")
	}
}

// When the restore task reports the copy's id, registration never lists the
// destination folders — the id is the answer.
func TestPrepareRegistersFromTaskFileID(t *testing.T) {
	deps, h, _ := newVideoEnv(t, func(up *videoUpstream) {
		up.taskFileID = "df1"
		up.failListsAfterRestore = true
	})
	job := readyVideoJob(t, h, `{"share_id":"VOabc123","file_id":"sf2"}`)
	if job["state"] != "ready" {
		t.Fatalf("job = %v", job)
	}
	rel, ok := relationOf(t, deps, "VOabc123", "sf2")
	if !ok || rel.CopyID != "df1" {
		t.Fatalf("relation = %+v ok=%v", rel, ok)
	}
}

// An empty file_id falls back to the before/after diff; the play must still
// succeed and the relation must still be registered.
func TestPrepareFallsBackToDiffWhenTaskFileIDEmpty(t *testing.T) {
	deps, h, _ := newVideoEnv(t, nil)
	job := readyVideoJob(t, h, `{"share_id":"VOabc123","file_id":"sf2"}`)
	if job["state"] != "ready" {
		t.Fatalf("job = %v", job)
	}
	rel, ok := relationOf(t, deps, "VOabc123", "sf2")
	if !ok || rel.CopyID != "df1" {
		t.Fatalf("relation = %+v ok=%v", rel, ok)
	}
}

// Only when the diff cannot identify any new file does the play fail — it
// keeps the attempt pending, writes no relation, and does not claim the
// restore completed.
func TestPrepareErrorsOnlyWhenDiffCannotIdentify(t *testing.T) {
	oldTimeout, oldInterval := restoreLocateTimeout, restoreLocateInterval
	restoreLocateTimeout, restoreLocateInterval = 50*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() {
		restoreLocateTimeout, restoreLocateInterval = oldTimeout, oldInterval
	})
	deps, _, up := newVideoEnv(t, func(up *videoUpstream) {
		up.restoreNothing = true
	})
	_, err := prepareVideo(context.Background(), deps, 1000,
		videoPrepareRequest{ShareID: "VOabc123", FileID: "sf2"})
	if !errors.Is(err, errRestoreUnconfirmed) || !strings.Contains(err.Error(), "转存结果暂未确认") {
		t.Fatalf("err = %v", err)
	}
	if rel, ok := relationOf(t, deps, "VOabc123", "sf2"); ok {
		t.Fatalf("relation written without a copy: %+v", rel)
	}
	if _, _, restores, _ := up.snapshot(); restores != 1 {
		t.Fatalf("restores = %d", restores)
	}
	if _, err := deps.Store.GetRestoreAttempt(context.Background(), 1000, "VOabc123", "sf2"); err != nil {
		t.Fatalf("attempt not retained: %v", err)
	}
}

// A transient upstream failure must not delete the relation and cause a
// duplicate restore.
func TestPrepareDoesNotDuplicateOnTransientError(t *testing.T) {
	deps, _, up := newVideoEnv(t, func(up *videoUpstream) {
		up.detailStatus["df1"] = 500
	})
	seedRelation(t, deps, "VOabc123", "sf2", testAccountID(1000), "df1")

	if _, err := prepareVideo(context.Background(), deps, 1000,
		videoPrepareRequest{ShareID: "VOabc123", FileID: "sf2"}); err == nil {
		t.Fatal("prepare succeeded despite the 500")
	}
	if _, ok := relationOf(t, deps, "VOabc123", "sf2"); !ok {
		t.Fatal("relation deleted on a transient error")
	}
	if _, _, restores, _ := up.snapshot(); restores != 0 {
		t.Fatalf("restores = %d, want no duplicate", restores)
	}
}

func TestNoteRestoreTaskCountsMissingFileID(t *testing.T) {
	resetRestoreStats()
	t.Cleanup(resetRestoreStats)
	noteRestoreTask(pikpak.Task{ID: "t1", FileID: "df1"}, "VO1", "acct-a")
	noteRestoreTask(pikpak.Task{ID: "t2"}, "VO1", "acct-a")
	noteRestoreTask(pikpak.Task{ID: "t3", FileID: ""}, "VO1", "acct-b")
	if got := restoreTaskTotal.Load(); got != 3 {
		t.Fatalf("total = %d", got)
	}
	if got := restoreTaskMissingFileID.Load(); got != 2 {
		t.Fatalf("empty = %d", got)
	}
}

// The favourite's ✅ comes from the relation table, and disappears with it.
func TestVideoFavoritesRestoredComesFromRelation(t *testing.T) {
	deps, h, _ := newVideoEnv(t, nil)
	fav, err := deps.Store.AddVideoFavorite(t.Context(), 1000, store.VideoFavorite{
		ShareID: "VOabc123", FileID: "sf2", Name: "new.mp4", Size: 50,
	})
	if err != nil {
		t.Fatalf("favorite: %v", err)
	}
	seedRelation(t, deps, "VOabc123", "sf2", testAccountID(1000), "df1")

	_, list := getJSON(t, h, "/api/video-favorites", "1000")
	items, _ := list["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["restored"] != true {
		t.Fatalf("with relation: %v", list["items"])
	}

	if err := deps.Store.DeleteShareFileCopy(t.Context(), 1000, "VOabc123", "sf2"); err != nil {
		t.Fatalf("delete relation: %v", err)
	}
	_, list = getJSON(t, h, "/api/video-favorites", "1000")
	items, _ = list["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["restored"] != false {
		t.Fatalf("without relation: %v", list["items"])
	}
	_ = fav
}
