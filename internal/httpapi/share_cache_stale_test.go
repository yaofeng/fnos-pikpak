package httpapi

import (
	"context"
	"net/http"
	"testing"
	"time"

	"fnos-pikpak/internal/pikpak"
	"fnos-pikpak/internal/store"
)

// A failed directory refresh must answer with the old rows and the failure
// category, while every other directory keeps its own clean state.
func TestShareCacheDirFailureKeepsSnapshotAndReportsError(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	deps, st, _ := newShareCacheRouteDeps(t, up)
	ctx := context.Background()
	fav, err := st.AddShareFavorite(ctx, 1000, "share-dir-failure", "资料合集", "")
	if err != nil {
		t.Fatalf("seed favorite: %v", err)
	}
	staleAt := time.Now().Add(-8 * 24 * time.Hour)
	if _, err := st.ReplaceShareCacheDir(ctx, 1000, fav.ShareID, "A", staleAt, true, []store.ShareCacheEntry{
		{ID: "oldA", ParentID: "A", Name: "oldA.bin", Kind: "drive#file", Size: 1},
	}); err != nil {
		t.Fatalf("seed A: %v", err)
	}
	if _, err := st.ReplaceShareCacheDir(ctx, 1000, fav.ShareID, "B", time.Now(), true, []store.ShareCacheEntry{
		{ID: "oldB", ParentID: "B", Name: "oldB.bin", Kind: "drive#file", Size: 1},
	}); err != nil {
		t.Fatalf("seed B: %v", err)
	}

	// Directory A failed and is backing off; a browse must not turn that into
	// an immediate retry storm.
	now := time.Now()
	if _, err := st.EnqueueCacheJob(ctx, store.CacheJob{
		UID: 1000, ShareID: fav.ShareID, FolderID: "A", Kind: store.CacheJobKindRefresh, Priority: 0,
	}); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	job, ok, err := st.ClaimCacheJob(ctx, 0, now, time.Minute)
	if err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}
	if err := st.FailCacheDirJob(ctx, job, string(shareCacheFailServer), "boom",
		now.Add(30*time.Minute), now, 1, 1); err != nil {
		t.Fatalf("fail A: %v", err)
	}

	h := NewMux(deps)
	rec, body := getJSON(t, h, "/api/share/files?share_id="+fav.ShareID+"&parent_id=A", "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("browse A: %d %v", rec.Code, body)
	}
	items, _ := body["items"].([]any)
	if len(items) != 1 || shareItemByName(t, items, "oldA.bin") == nil {
		t.Fatalf("A lost its snapshot: %v", body["items"])
	}
	if body["stale"] != true {
		t.Fatalf("stale = %v, want true", body["stale"])
	}
	if body["error_kind"] != string(shareCacheFailServer) {
		t.Fatalf("error_kind = %v, want server", body["error_kind"])
	}
	if body["refreshing"] != false {
		t.Fatalf("refreshing = %v, want false while the task is backing off", body["refreshing"])
	}
	if body["fetched_at"] == "" || body["checked_at"] == "" {
		t.Fatalf("timestamps missing: fetched_at=%v checked_at=%v", body["fetched_at"], body["checked_at"])
	}
	if body["generation"] != float64(1) {
		t.Fatalf("generation = %v, want 1", body["generation"])
	}

	// B was never touched by A's failure.
	rec, body = getJSON(t, h, "/api/share/files?share_id="+fav.ShareID+"&parent_id=B", "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("browse B: %d %v", rec.Code, body)
	}
	items, _ = body["items"].([]any)
	if len(items) != 1 || shareItemByName(t, items, "oldB.bin") == nil {
		t.Fatalf("B = %v", body["items"])
	}
	if body["stale"] != false || body["error_kind"] != "" || body["refreshing"] != false {
		t.Fatalf("B inherited A's failure: stale=%v error_kind=%v refreshing=%v",
			body["stale"], body["error_kind"], body["refreshing"])
	}
}

// A queued or running directory task is what the browser polls for: the stale
// page must say refreshing=true so a bounded silent refresh can start.
func TestShareCacheStaleDirReportsRefreshingWhileTaskRuns(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	deps, st, _ := newShareCacheRouteDeps(t, up)
	ctx := context.Background()
	fav, err := st.AddShareFavorite(ctx, 1000, "share-refreshing", "资料合集", "")
	if err != nil {
		t.Fatalf("seed favorite: %v", err)
	}
	staleAt := time.Now().Add(-8 * 24 * time.Hour)
	if _, err := st.ReplaceShareCacheDir(ctx, 1000, fav.ShareID, "", staleAt, true, []store.ShareCacheEntry{
		{ID: "old", ParentID: "", Name: "old.bin", Kind: "drive#file", Size: 1},
	}); err != nil {
		t.Fatalf("seed dir: %v", err)
	}
	if _, err := st.EnqueueCacheJob(ctx, store.CacheJob{
		UID: 1000, ShareID: fav.ShareID, FolderID: "", Kind: store.CacheJobKindRefresh, Priority: 0,
	}); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	if _, ok, err := st.ClaimCacheJob(ctx, 0, time.Now(), time.Minute); err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}

	h := NewMux(deps)
	rec, body := getJSON(t, h, "/api/share/files?share_id="+fav.ShareID, "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("browse: %d %v", rec.Code, body)
	}
	if body["stale"] != true {
		t.Fatalf("stale = %v, want true", body["stale"])
	}
	if body["refreshing"] != true {
		t.Fatalf("refreshing = %v, want true while the task holds its lease", body["refreshing"])
	}
	if body["error_kind"] != "" {
		t.Fatalf("error_kind = %v, want empty for a healthy stale directory", body["error_kind"])
	}
}

// Retry windows carry ±20% jitter so directories that failed together do not
// all retry in the same second; a server Retry-After stays a hard floor.
func TestShareCacheFailureBackoffJitter(t *testing.T) {
	base := shareCacheFailureWindow(shareCacheFailServer)
	low, high := base*8/10, base*12/10
	seen := map[time.Duration]bool{}
	for i := 0; i < 200; i++ {
		kind, wait := shareCacheFailurePolicy(&pikpak.APIError{Status: http.StatusBadGateway})
		if kind != shareCacheFailServer {
			t.Fatalf("kind = %s, want server", kind)
		}
		if wait < low || wait > high {
			t.Fatalf("backoff = %v, want within [%v, %v]", wait, low, high)
		}
		seen[wait] = true
	}
	if len(seen) < 2 {
		t.Fatalf("backoff never varied across 200 samples: %v", seen)
	}

	for i := 0; i < 50; i++ {
		_, wait := shareCacheFailurePolicy(&pikpak.APIError{
			Status: http.StatusTooManyRequests, RetryAfter: time.Hour,
		})
		if wait < time.Hour {
			t.Fatalf("retry-after was shortened to %v", wait)
		}
	}
}

// The jittered wait must land on the durable task and the directory row, not
// only in memory: a restart resumes the backoff instead of retrying at once.
func TestShareCacheFailureBackoffPersistsOnDirectory(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	up.setFailDetail(true)
	deps, st, _ := newShareCacheRouteDeps(t, up)
	ctx := context.Background()
	fav, err := st.AddShareFavorite(ctx, 1000, "share-backoff-dir", "资料合集", "")
	if err != nil {
		t.Fatalf("seed favorite: %v", err)
	}
	if _, err := st.ReplaceShareCacheDir(ctx, 1000, fav.ShareID, "", time.Now().Add(-2*time.Hour), true, []store.ShareCacheEntry{
		{ID: "old", ParentID: "", Name: "old.bin", Kind: "drive#file", Size: 1},
	}); err != nil {
		t.Fatalf("seed dir: %v", err)
	}

	attemptAt := time.Now()
	if err := crawlShareCache(ctx, deps, 1000, fav.ShareID, true, nil); err == nil {
		t.Fatal("crawl succeeded against a failing upstream")
	}
	jobs, err := st.ListActiveCacheJobs(ctx, 1000, fav.ShareID)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("active jobs = %+v err=%v", jobs, err)
	}
	backoff := jobs[0].NotBefore.Sub(attemptAt)
	base := shareCacheFailureWindow(shareCacheFailServer)
	if backoff < base*8/10-2*time.Second || backoff > base*12/10+2*time.Second {
		t.Fatalf("persisted backoff = %v, want about %v ±20%%", backoff, base)
	}

	dir, rows, err := st.GetShareCacheDir(ctx, 1000, fav.ShareID, "")
	if err != nil || len(rows) != 1 || rows[0].ID != "old" {
		t.Fatalf("old snapshot = %+v rows=%+v err=%v", dir, rows, err)
	}
	if dir.ErrorKind != string(shareCacheFailServer) {
		t.Fatalf("directory error_kind = %q, want server", dir.ErrorKind)
	}
	if !dir.NextAttemptAt.Equal(jobs[0].NotBefore) {
		t.Fatalf("directory next_attempt_at = %v, job not_before = %v", dir.NextAttemptAt, jobs[0].NotBefore)
	}
}
