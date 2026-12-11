package store

import (
	"context"
	"os"
	"testing"
	"time"
)

// pinCacheClock replaces the cache clock for one test without sleeping. The
// returned function moves it forward.
func pinCacheClock(t *testing.T, at time.Time) func(time.Time) {
	t.Helper()
	previous := cacheNow
	current := at
	cacheNow = func() time.Time { return current }
	t.Cleanup(func() { cacheNow = previous })
	return func(next time.Time) { current = next }
}

func testCacheEntries() []ShareCacheEntry {
	return []ShareCacheEntry{
		{ID: "f1", ParentID: "dir", Name: "a.bin", Kind: "drive#file", Size: 5},
		{ID: "F2", ParentID: "dir", Name: "子目录", Kind: "drive#folder"},
	}
}

// stageCacheDirJobForTest enqueues one directory task, claims it and stages
// the given listing without completing it, so a test can isolate the
// completion transaction.
func stageCacheDirJobForTest(t *testing.T, s *Store, uid int, shareID, folderID string, at time.Time, entries []ShareCacheEntry) CacheJob {
	t.Helper()
	ctx := context.Background()
	job := mustEnqueueJob(t, s, CacheJob{
		UID: uid, ShareID: shareID, FolderID: folderID,
		Kind: CacheJobKindRefresh, Priority: 3,
	})
	claimed, ok, err := s.ClaimCacheJob(ctx, 0, at, time.Minute)
	if err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}
	if claimed.ID != job.ID {
		t.Fatalf("claimed job %d, want %d", claimed.ID, job.ID)
	}
	cp := CacheJobCheckpoint{PagesDone: 1, EntriesDone: len(entries)}
	if err := s.StageCacheJobPage(ctx, claimed, entries, cp); err != nil {
		t.Fatalf("stage: %v", err)
	}
	return claimed
}

func completeStagedJobForTest(t *testing.T, s *Store, job CacheJob, at time.Time, entries []ShareCacheEntry) CacheDirSwap {
	t.Helper()
	swap, err := s.CompleteCacheDirJob(context.Background(), job, at, CacheDirContentHash(entries),
		job.FolderID == "", "", "", at, 1)
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	return swap
}

// completeCacheDirForTest stages and completes one directory through the same
// durable machinery production uses, returning the swap result.
func completeCacheDirForTest(t *testing.T, s *Store, uid int, shareID, folderID string, at time.Time, entries []ShareCacheEntry) CacheDirSwap {
	t.Helper()
	job := stageCacheDirJobForTest(t, s, uid, shareID, folderID, at, entries)
	return completeStagedJobForTest(t, s, job, at, entries)
}

func TestShareCacheCheckedAtOnReplaceAndTouch(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	checked := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	pinCacheClock(t, checked)

	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "S1", "dir", checked, true, testCacheEntries()); err != nil {
		t.Fatalf("replace: %v", err)
	}
	dir, err := s.GetShareCacheDirMeta(ctx, 1000, "S1", "dir")
	if err != nil {
		t.Fatalf("meta: %v", err)
	}
	if !dir.CheckedAt.Equal(checked) {
		t.Fatalf("checked_at = %v, want %v", dir.CheckedAt, checked)
	}
	if dir.Layer != ShareCacheLayerCold {
		t.Fatalf("never-accessed layer = %q, want cold", dir.Layer)
	}
	if want := checked.Add(ShareCacheColdTTL); !dir.NextRefreshAt.Equal(want) {
		t.Fatalf("next_refresh_at = %v, want %v", dir.NextRefreshAt, want)
	}
	if dir.ContentHash == "" || dir.ContentHash != CacheDirContentHash(testCacheEntries()) {
		t.Fatalf("content hash not recorded: %q", dir.ContentHash)
	}
	if dir.NoChangeCount != 0 {
		t.Fatalf("no_change_count = %d, want 0", dir.NoChangeCount)
	}
	if !dir.LastAccessedAt.IsZero() {
		t.Fatalf("last_accessed_at = %v, want zero", dir.LastAccessedAt)
	}

	// Opening the directory makes it interactive. The next refresh is measured
	// from the last check, not from now: a check that is already older than the
	// interactive window leaves the directory due immediately.
	opened := checked.Add(time.Hour)
	if err := s.TouchShareCacheDirAccess(ctx, 1000, "S1", "dir", opened); err != nil {
		t.Fatalf("touch: %v", err)
	}
	dir, err = s.GetShareCacheDirMeta(ctx, 1000, "S1", "dir")
	if err != nil {
		t.Fatalf("meta after touch: %v", err)
	}
	if !dir.LastAccessedAt.Equal(opened) {
		t.Fatalf("last_accessed_at = %v, want %v", dir.LastAccessedAt, opened)
	}
	if dir.Layer != ShareCacheLayerInteractive {
		t.Fatalf("layer after touch = %q, want interactive", dir.Layer)
	}
	if want := checked.Add(ShareCacheInteractiveTTL); !dir.NextRefreshAt.Equal(want) {
		t.Fatalf("next_refresh_at after touch = %v, want %v", dir.NextRefreshAt, want)
	}
	if dir.ContentHash == "" {
		t.Fatal("touch cleared the content hash")
	}

	// Touching a directory that is not cached is a silent no-op.
	if err := s.TouchShareCacheDirAccess(ctx, 1000, "S1", "missing", opened); err != nil {
		t.Fatalf("touch missing: %v", err)
	}
}

func TestShareCacheCheckedAtCalibrationSkipsEntryWrites(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	checked := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	setClock := pinCacheClock(t, checked)
	entries := testCacheEntries()
	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "S1", "dir", checked, true, entries); err != nil {
		t.Fatalf("seed: %v", err)
	}
	seed, err := s.GetShareCacheDirMeta(ctx, 1000, "S1", "dir")
	if err != nil {
		t.Fatalf("seed meta: %v", err)
	}

	// Count every write to the entry table. A calibration with unchanged
	// content must not touch it at all.
	writeDB := cacheWriteDBForTest(t, s)
	if _, err := writeDB.Exec(`
CREATE TABLE IF NOT EXISTS entry_writes (n INTEGER NOT NULL);
DELETE FROM entry_writes;
INSERT INTO entry_writes(n) VALUES (0);
CREATE TRIGGER IF NOT EXISTS count_entry_insert AFTER INSERT ON share_cache_entries
BEGIN UPDATE entry_writes SET n = n + 1; END;
CREATE TRIGGER IF NOT EXISTS count_entry_update AFTER UPDATE ON share_cache_entries
BEGIN UPDATE entry_writes SET n = n + 1; END;
CREATE TRIGGER IF NOT EXISTS count_entry_delete AFTER DELETE ON share_cache_entries
BEGIN UPDATE entry_writes SET n = n + 1; END;`); err != nil {
		t.Fatalf("install write counter: %v", err)
	}

	// Three calibrations in a row find the same content. The first two keep the
	// interactive base window; the third crosses the threshold and doubles it.
	opened := checked
	if err := s.TouchShareCacheDirAccess(ctx, 1000, "S1", "dir", opened); err != nil {
		t.Fatalf("touch: %v", err)
	}
	at := checked.Add(time.Minute)
	setClock(at)

	// Stage the first calibration before the checkpoint: the WAL gate measures
	// the completion transaction, not the queue and page writes that precede it.
	first := stageCacheDirJobForTest(t, s, 1000, "S1", "dir", at, entries)
	if _, err := writeDB.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatalf("checkpoint: %v", err)
	}
	walPath := s.CacheDBPath() + "-wal"
	sizeBefore := int64(0)
	if info, err := os.Stat(walPath); err == nil {
		sizeBefore = info.Size()
	}

	for i := 1; i <= 3; i++ {
		if i > 1 {
			at = at.Add(5 * time.Minute)
			setClock(at)
		}
		var swap CacheDirSwap
		if i == 1 {
			swap = completeStagedJobForTest(t, s, first, at, entries)
		} else {
			swap = completeCacheDirForTest(t, s, 1000, "S1", "dir", at, entries)
		}
		if !swap.Unchanged {
			t.Fatalf("calibration %d rewrote the directory", i)
		}
		dir, err := s.GetShareCacheDirMeta(ctx, 1000, "S1", "dir")
		if err != nil {
			t.Fatalf("meta after calibration %d: %v", i, err)
		}
		if dir.NoChangeCount != i {
			t.Fatalf("no_change_count after %d = %d, want %d", i, dir.NoChangeCount, i)
		}
		if !dir.CheckedAt.Equal(at) {
			t.Fatalf("checked_at = %v, want %v", dir.CheckedAt, at)
		}
		if dir.Generation != seed.Generation {
			t.Fatalf("calibration bumped generation: %d -> %d", seed.Generation, dir.Generation)
		}
		if dir.ItemCount != seed.ItemCount || !dir.FetchedAt.Equal(seed.FetchedAt) {
			t.Fatalf("calibration touched the snapshot: %+v vs %+v", dir, seed)
		}
		wantTTL := ShareCacheInteractiveTTL
		if i >= 3 {
			wantTTL = 2 * ShareCacheInteractiveTTL
		}
		if want := at.Add(wantTTL); !dir.NextRefreshAt.Equal(want) {
			t.Fatalf("next_refresh_at after %d = %v, want %v", i, dir.NextRefreshAt, want)
		}
		if i == 1 {
			// One calibration pass must stay a handful of pages. Measured on the
			// first pass so the following passes and the real change do not
			// accumulate into the comparison.
			sizeAfter := int64(0)
			if info, err := os.Stat(walPath); err == nil {
				sizeAfter = info.Size()
			}
			if growth := sizeAfter - sizeBefore; growth > 64<<10 {
				t.Fatalf("one calibration grew the WAL by %d bytes, want <=64 KiB", growth)
			} else {
				t.Logf("one unchanged calibration grew the WAL by %d bytes (limit %d)", growth, 64<<10)
			}
		}
	}

	var writes int
	if err := writeDB.QueryRow(`SELECT n FROM entry_writes`).Scan(&writes); err != nil {
		t.Fatalf("read counter: %v", err)
	}
	if writes != 0 {
		t.Fatalf("calibration wrote %d entry rows, want 0", writes)
	}

	// A real change resets the counter, falls back to the layer's base window
	// and bumps the generation for in-flight page cursors.
	changed := append([]ShareCacheEntry(nil), entries...)
	changed[0].Size = 6
	at = at.Add(time.Minute)
	setClock(at)
	swap := completeCacheDirForTest(t, s, 1000, "S1", "dir", at, changed)
	if swap.Unchanged {
		t.Fatal("changed content was reported as unchanged")
	}
	dir, err := s.GetShareCacheDirMeta(ctx, 1000, "S1", "dir")
	if err != nil {
		t.Fatalf("meta after change: %v", err)
	}
	if dir.NoChangeCount != 0 {
		t.Fatalf("no_change_count after change = %d, want 0", dir.NoChangeCount)
	}
	if dir.Generation != seed.Generation+1 {
		t.Fatalf("generation after change = %d, want %d", dir.Generation, seed.Generation+1)
	}
	if want := at.Add(ShareCacheInteractiveTTL); !dir.NextRefreshAt.Equal(want) {
		t.Fatalf("next_refresh_at after change = %v, want %v", dir.NextRefreshAt, want)
	}
	if dir.ContentHash != CacheDirContentHash(changed) {
		t.Fatalf("content hash after change = %q", dir.ContentHash)
	}
	if !dir.FetchedAt.Equal(at) {
		t.Fatalf("fetched_at after change = %v, want %v", dir.FetchedAt, at)
	}
}

func TestShareCacheDirsDueForAudit(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	// The rows were written eight days ago: their seven-day promise has expired.
	pinCacheClock(t, now.Add(-8*24*time.Hour))

	fav, err := s.AddShareFavorite(ctx, 1000, "S1", "Share One", "")
	if err != nil {
		t.Fatalf("favorite: %v", err)
	}
	_ = fav
	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "S1", "", now.Add(-8*24*time.Hour), true,
		[]ShareCacheEntry{{ID: "d1", ParentID: "", Name: "Sub", Kind: "drive#folder"}}); err != nil {
		t.Fatalf("seed root: %v", err)
	}
	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "S1", "d1", now.Add(-8*24*time.Hour), true,
		[]ShareCacheEntry{{ID: "f1", ParentID: "d1", Name: "a.bin", Kind: "drive#file"}}); err != nil {
		t.Fatalf("seed child: %v", err)
	}
	// An unfavourited share must stay out of the audit.
	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "S2", "", now.Add(-8*24*time.Hour), true,
		[]ShareCacheEntry{{ID: "x", ParentID: "", Name: "x", Kind: "drive#file"}}); err != nil {
		t.Fatalf("seed unfavourited: %v", err)
	}

	due, err := s.ListDueShareCacheDirs(ctx, 1000, now, 0)
	if err != nil {
		t.Fatalf("list due: %v", err)
	}
	if len(due) != 2 {
		t.Fatalf("due dirs = %d, want 2: %+v", len(due), due)
	}
	for _, d := range due {
		if d.ShareID != "S1" {
			t.Fatalf("unfavourited share leaked into due list: %+v", d)
		}
	}

	n, err := s.EnqueueDueAuditCacheJobs(ctx, now, 4)
	if err != nil {
		t.Fatalf("enqueue audit: %v", err)
	}
	if n != 2 {
		t.Fatalf("queued audits = %d, want 2", n)
	}
	// A second sweep must not duplicate work already queued.
	n, err = s.EnqueueDueAuditCacheJobs(ctx, now, 4)
	if err != nil {
		t.Fatalf("second enqueue audit: %v", err)
	}
	if n != 0 {
		t.Fatalf("second sweep queued %d duplicates", n)
	}
	jobs, err := s.ListActiveCacheJobs(ctx, 1000, "S1")
	if err != nil {
		t.Fatalf("list jobs: %v", err)
	}
	for _, job := range jobs {
		if job.Kind != CacheJobKindAudit || job.Priority != 4 {
			t.Fatalf("audit job = %+v, want kind audit priority 4", job)
		}
	}
}
