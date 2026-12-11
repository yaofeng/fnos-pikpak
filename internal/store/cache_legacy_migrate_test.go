package store

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

// seedLegacyShare writes one share's directories, entries and state into the
// business database, exactly as the pre-split crawler would have left them.
func seedLegacyShare(t *testing.T, s *Store, uid int, shareID string, dirs, perDir int, at time.Time) {
	t.Helper()
	ctx := context.Background()
	entries := 0
	for d := 0; d < dirs; d++ {
		folderID := ""
		if d > 0 {
			folderID = fmt.Sprintf("%s-d%d", shareID, d)
		}
		if _, err := s.db.ExecContext(ctx, `
INSERT INTO share_cache_dirs(uid, share_id, folder_id, fetched_at, complete, item_count)
VALUES(?,?,?,?,?,?)`, uid, shareID, folderID, at.Format(time.RFC3339Nano), 1, perDir); err != nil {
			t.Fatalf("seed legacy dir: %v", err)
		}
		for i := 0; i < perDir; i++ {
			if _, err := s.db.ExecContext(ctx, `
INSERT INTO share_cache_entries(uid, share_id, file_id, parent_id, name, name_lower, kind, size)
VALUES(?,?,?,?,?,?,?,?)`,
				uid, shareID, fmt.Sprintf("%s-%d-%d", shareID, d, i), folderID,
				fmt.Sprintf("File %d-%d", d, i), fmt.Sprintf("file %d-%d", d, i), "drive#file", i); err != nil {
				t.Fatalf("seed legacy entry: %v", err)
			}
			entries++
		}
	}
	if _, err := s.db.ExecContext(ctx, `
INSERT INTO share_cache_state(uid, share_id, title, owner, indexed_at, attempted_at,
  dirs, entries, truncated, error, error_kind)
VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
		uid, shareID, "Share "+shareID, "owner", at.Format(time.RFC3339Nano),
		at.Format(time.RFC3339Nano), dirs, entries, 0, "", ""); err != nil {
		t.Fatalf("seed legacy state: %v", err)
	}
}

// cacheRowCount counts rows in one cache database table.
func cacheRowCount(t *testing.T, s *Store, table string) int64 {
	t.Helper()
	var n int64
	if err := s.cache.read.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
		t.Fatalf("count cache %s: %v", table, err)
	}
	return n
}

func TestCacheMigrationCopiesLegacyAndReportsProgress(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	seedLegacyShare(t, s, 1000, "VO1", 2, 3, at)
	seedLegacyShare(t, s, 1001, "VO2", 1, 2, at)
	// The favorite existed before the split; the copied state must carry the
	// mirror's flags so the upgraded UI still counts it as favourited.
	if _, err := s.AddShareFavorite(ctx, 1000, "VO1", "Share VO1", ""); err != nil {
		t.Fatalf("add favorite: %v", err)
	}

	if err := s.migrateLegacyCache(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	status, ok := s.CacheMigrationStatus()
	if !ok {
		t.Fatal("cache migration status reports the split disabled")
	}
	if !status.Finished || status.Running || status.Done != 2 || status.Total != 2 {
		t.Fatalf("status = %+v, want finished 2/2", status)
	}
	if got := cacheRowCount(t, s, "share_cache_dirs"); got != 3 {
		t.Fatalf("cache dirs = %d, want 3", got)
	}
	if got := cacheRowCount(t, s, "share_cache_entries"); got != 8 {
		t.Fatalf("cache entries = %d, want 8", got)
	}
	if got := cacheRowCount(t, s, "share_cache_state"); got != 2 {
		t.Fatalf("cache states = %d, want 2", got)
	}
	var fav, active int
	if err := s.cache.read.QueryRow(`
SELECT favorited, active FROM share_cache_state WHERE uid = 1000 AND share_id = 'VO1'`).Scan(&fav, &active); err != nil {
		t.Fatalf("read migrated favorite flags: %v", err)
	}
	if fav != 1 || active != 1 {
		t.Fatalf("migrated state flags = %d/%d, want 1/1", fav, active)
	}

	// The legacy rows stay for the rollback period.
	var legacyDirs int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM share_cache_dirs`).Scan(&legacyDirs); err != nil {
		t.Fatalf("count legacy: %v", err)
	}
	if legacyDirs != 3 {
		t.Fatalf("legacy dirs = %d, want 3", legacyDirs)
	}

	// Reads now come from the private database, with the same content.
	dir, rows, err := s.GetShareCacheDir(ctx, 1000, "VO1", "")
	if err != nil || !dir.Complete || len(rows) != 3 {
		t.Fatalf("dir=%+v rows=%d err=%v", dir, len(rows), err)
	}

	// A second pass is a no-op.
	if err := s.migrateLegacyCache(ctx); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	if got := cacheRowCount(t, s, "share_cache_entries"); got != 8 {
		t.Fatalf("second pass changed entries: %d", got)
	}
}

func TestCacheMigrationResumesAfterInterruption(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	const shares = 30
	for i := 0; i < shares; i++ {
		seedLegacyShare(t, s, 1000, fmt.Sprintf("S%02d", i), 1, 2, at)
	}

	// Simulate the process dying after the fifth share committed.
	s.cache.migrationHook = func(done int64) error {
		if done == 5 {
			return context.Canceled
		}
		return nil
	}
	err := s.migrateLegacyCache(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted migrate error = %v, want context.Canceled", err)
	}
	status, _ := s.CacheMigrationStatus()
	if status.Finished || status.Done != 5 || status.Total != shares {
		t.Fatalf("interrupted status = %+v, want done 5/%d unfinished", status, shares)
	}
	if got := cacheRowCount(t, s, "share_cache_dirs"); got != 5 {
		t.Fatalf("cache dirs after interruption = %d, want 5", got)
	}

	// The next start continues from the persisted cursor.
	s.cache.migrationHook = nil
	if err := s.migrateLegacyCache(ctx); err != nil {
		t.Fatalf("resume: %v", err)
	}
	status, _ = s.CacheMigrationStatus()
	if !status.Finished || status.Done != shares || status.Total != shares {
		t.Fatalf("resumed status = %+v, want finished %d/%d", status, shares, shares)
	}
	if got := cacheRowCount(t, s, "share_cache_dirs"); got != shares {
		t.Fatalf("cache dirs after resume = %d, want %d", got, shares)
	}
	if got := cacheRowCount(t, s, "share_cache_entries"); got != shares*2 {
		t.Fatalf("cache entries after resume = %d, want %d", got, shares*2)
	}
}

// TestCacheMigration500k seeds the documented 500k-row cache in the business
// database, then measures startup (which must stay under 2s) and the background
// copy. Its log line is the source of the PR's migration numbers.
func TestCacheMigration500k(t *testing.T) {
	if testing.Short() {
		t.Skip("500k migration is skipped in -short mode")
	}
	if raceBuild {
		t.Skip("500k migration is skipped under -race: seeding and copying 500k rows through the race-instrumented SQLite exceeds the package timeout without adding concurrency signal; the non-race run covers it")
	}
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "pikpak.db")
	keyPath := filepath.Join(dir, "secret.key")
	s, err := Open(dbPath, keyPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}

	at := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	const (
		shares    = 20
		perShare  = 25_000
		totalRows = shares * perShare
	)
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatalf("seed begin: %v", err)
	}
	entryStmt, err := tx.Prepare(`
INSERT INTO share_cache_entries(uid, share_id, file_id, parent_id, name, name_lower, kind, size)
VALUES(?,?,?,?,?,?,?,?)`)
	if err != nil {
		t.Fatalf("seed prepare: %v", err)
	}
	for sh := 0; sh < shares; sh++ {
		shareID := fmt.Sprintf("BULK%02d", sh)
		if _, err := tx.Exec(`
INSERT INTO share_cache_dirs(uid, share_id, folder_id, fetched_at, complete, item_count)
VALUES(?,?,?,?,?,?)`, 1000, shareID, "", at.Format(time.RFC3339Nano), 1, perShare); err != nil {
			t.Fatalf("seed dir: %v", err)
		}
		for i := 0; i < perShare; i++ {
			name := fmt.Sprintf("批量文件 %02d-%05d.mkv", sh, i)
			if _, err := entryStmt.Exec(1000, shareID, fmt.Sprintf("f-%02d-%05d", sh, i), "",
				name, name, "drive#file", i); err != nil {
				t.Fatalf("seed entry: %v", err)
			}
		}
		if _, err := tx.Exec(`
INSERT INTO share_cache_state(uid, share_id, title, owner, indexed_at, attempted_at,
  dirs, entries, truncated, error, error_kind)
VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
			1000, shareID, "Bulk "+shareID, "owner", at.Format(time.RFC3339Nano),
			at.Format(time.RFC3339Nano), 1, perShare, 0, "", ""); err != nil {
			t.Fatalf("seed state: %v", err)
		}
	}
	entryStmt.Close()
	if err := tx.Commit(); err != nil {
		t.Fatalf("seed commit: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("close seeded store: %v", err)
	}

	// Startup must only create/check the cache schema, never copy 500k rows.
	start := time.Now()
	s, err = Open(dbPath, keyPath)
	startup := time.Since(start)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if startup > 2*time.Second {
		t.Fatalf("startup with a 500k legacy cache took %v, want <= 2s", startup)
	}
	if got := cacheRowCount(t, s, "share_cache_entries"); got != 0 {
		t.Fatalf("startup copied %d entries synchronously, want 0", got)
	}

	start = time.Now()
	if err := s.migrateLegacyCache(context.Background()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	copied := time.Since(start)
	if got := cacheRowCount(t, s, "share_cache_entries"); got != totalRows {
		t.Fatalf("migrated entries = %d, want %d", got, totalRows)
	}
	status, _ := s.CacheMigrationStatus()
	if !status.Finished || status.Done != shares || status.Total != shares {
		t.Fatalf("status = %+v, want finished %d/%d", status, shares, shares)
	}
	t.Logf("startup with 500k legacy rows: %v; background copy of %d rows across %d shares: %v",
		startup, totalRows, shares, copied)
}

// A folder the new crawler already refreshed must not receive the legacy rows
// of its old snapshot during the background copy: that would resurrect files
// the crawl no longer sees inside a directory marked complete.
func TestCacheMigrationDoesNotResurrectOverwrittenFolder(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	base := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	insertLegacyCacheDir(t, s, 1000, "VO1", "", base, true, []ShareCacheEntry{
		{ID: "old-a", ParentID: "", Name: "removed.mp4", Kind: "drive#file"},
		{ID: "old-b", ParentID: "", Name: "kept.mp4", Kind: "drive#file"},
	})
	insertLegacyCacheDir(t, s, 1000, "VO1", "d1", base, true, []ShareCacheEntry{
		{ID: "child", ParentID: "d1", Name: "child.mp4", Kind: "drive#file"},
	})
	insertLegacyCacheState(t, s, 1000, "VO1", "Legacy Share")

	// The upgraded app crawled the root before the copy reached this share.
	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "VO1", "", base.Add(time.Hour), true, []ShareCacheEntry{
		{ID: "new-a", ParentID: "", Name: "fresh.mp4", Kind: "drive#file"},
	}); err != nil {
		t.Fatalf("replace: %v", err)
	}

	if err := s.migrateLegacyCache(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	_, rootRows, err := s.GetShareCacheDir(ctx, 1000, "VO1", "")
	if err != nil || len(rootRows) != 1 || rootRows[0].ID != "new-a" {
		t.Fatalf("root rows = %+v err=%v, want only the fresh crawl", rootRows, err)
	}
	_, childRows, err := s.GetShareCacheDir(ctx, 1000, "VO1", "d1")
	if err != nil || len(childRows) != 1 || childRows[0].ID != "child" {
		t.Fatalf("uncopied folder rows = %+v err=%v", childRows, err)
	}
}
