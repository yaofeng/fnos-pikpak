package store

import (
	"context"
	"testing"
	"time"
)

// A failed directory refresh must be visible on the directory itself: the
// previous snapshot stays readable, error_kind names the cause and
// next_attempt_at is the persisted retry moment. A later successful write
// clears both stamps.
func TestShareCacheDirFailureFieldsRoundTrip(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	old := now.Add(-48 * time.Hour)

	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "S1", "A", old, true, []ShareCacheEntry{
		{ID: "old", ParentID: "A", Name: "old.bin", Kind: "drive#file", Size: 1},
	}); err != nil {
		t.Fatalf("seed dir: %v", err)
	}
	if _, err := s.EnqueueCacheJob(ctx, CacheJob{
		UID: 1000, ShareID: "S1", FolderID: "A", Kind: CacheJobKindRefresh, Priority: 0,
	}); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	job, ok, err := s.ClaimCacheJob(ctx, 0, now, time.Minute)
	if err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}
	if job.FolderID != "A" {
		t.Fatalf("claimed %q, want A", job.FolderID)
	}
	next := now.Add(37 * time.Minute)
	if err := s.FailCacheDirJob(ctx, job, "server", "boom", next, now, 1, 1); err != nil {
		t.Fatalf("fail: %v", err)
	}

	check := func(t *testing.T, dir ShareCacheDir, rows []ShareCacheEntry, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("read dir: %v", err)
		}
		if len(rows) != 1 || rows[0].ID != "old" {
			t.Fatalf("failure dropped the old snapshot: %+v", rows)
		}
		if dir.ErrorKind != "server" {
			t.Fatalf("error_kind = %q, want server", dir.ErrorKind)
		}
		if !dir.NextAttemptAt.Equal(next) {
			t.Fatalf("next_attempt_at = %v, want %v", dir.NextAttemptAt, next)
		}
	}

	dir, rows, err := s.GetShareCacheDir(ctx, 1000, "S1", "A")
	check(t, dir, rows, err)

	meta, err := s.GetShareCacheDirMeta(ctx, 1000, "S1", "A")
	if err != nil || meta.ErrorKind != "server" || !meta.NextAttemptAt.Equal(next) {
		t.Fatalf("meta = %+v err=%v", meta, err)
	}

	pageDir, _, _, _, _, err := s.GetShareCacheDirPage(ctx, 1000, "S1", "A", "", 50)
	if err != nil || pageDir.ErrorKind != "server" || !pageDir.NextAttemptAt.Equal(next) {
		t.Fatalf("page dir = %+v err=%v", pageDir, err)
	}

	dirs, err := s.ListShareCacheDirs(ctx, 1000, "S1")
	if err != nil || len(dirs) != 1 || dirs[0].ErrorKind != "server" || !dirs[0].NextAttemptAt.Equal(next) {
		t.Fatalf("listed dirs = %+v err=%v", dirs, err)
	}

	// A successful write is evidence the directory is healthy again.
	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "S1", "A", now, true, []ShareCacheEntry{
		{ID: "new", ParentID: "A", Name: "new.bin", Kind: "drive#file", Size: 2},
	}); err != nil {
		t.Fatalf("replace: %v", err)
	}
	dir, _, err = s.GetShareCacheDir(ctx, 1000, "S1", "A")
	if err != nil {
		t.Fatalf("reread: %v", err)
	}
	if dir.ErrorKind != "" || !dir.NextAttemptAt.IsZero() {
		t.Fatalf("success did not clear the failure: kind=%q next=%v", dir.ErrorKind, dir.NextAttemptAt)
	}
}
