package store

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// cacheDBForTest opens the cache database the store writes to, read-only. It
// fails when the store is not running with a separate cache database.
func cacheDBForTest(t *testing.T, s *Store) *sql.DB {
	t.Helper()
	path := s.CacheDBPath()
	if path == "" {
		t.Fatal("cache database is disabled, want pikpak-cache.db")
	}
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=query_only(1)")
	if err != nil {
		t.Fatalf("open cache db: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// cacheWriteDBForTest opens a second writable connection to the cache database
// so a test can simulate drift or inspect rows without going through the store.
func cacheWriteDBForTest(t *testing.T, s *Store) *sql.DB {
	t.Helper()
	path := s.CacheDBPath()
	if path == "" {
		t.Fatal("cache database is disabled")
	}
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatalf("open cache db for writing: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestCacheDBCreatesSchemaV2(t *testing.T) {
	s, dir := newStore(t)

	wantPath := filepath.Join(dir, "pikpak-cache.db")
	if got := s.CacheDBPath(); got != wantPath {
		t.Fatalf("CacheDBPath = %q, want %q", got, wantPath)
	}
	info, err := os.Stat(wantPath)
	if err != nil {
		t.Fatalf("stat cache db: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("cache db mode = %o, want 600", perm)
	}

	db := cacheDBForTest(t, s)
	for _, table := range []string{
		"share_cache_dirs", "share_cache_entries", "share_cache_state", "cache_meta", "cache_favorites",
		"cache_jobs", "cache_job_runs", "share_cache_stage", "share_cache_fts",
	} {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&n); err != nil {
			t.Fatalf("lookup %s: %v", table, err)
		}
		if n != 1 {
			t.Fatalf("cache db has no table %q", table)
		}
	}
	for key, want := range map[string]string{"layout_version": "2", "schema_version": "2"} {
		var got string
		if err := db.QueryRow(`SELECT value FROM cache_meta WHERE key = ?`, key).Scan(&got); err != nil {
			t.Fatalf("cache_meta %s: %v", key, err)
		}
		if got != want {
			t.Fatalf("cache_meta %s = %q, want %q", key, got, want)
		}
	}

	// The v2 columns later PRs rely on must exist from the first schema.
	wantColumns := map[string][]string{
		"share_cache_dirs": {
			"checked_at", "last_accessed_at", "next_refresh_at", "layer", "content_hash",
			"no_change_count", "next_attempt_at", "error_kind", "generation",
		},
		"share_cache_state": {"favorited", "active", "last_accessed_at", "generation"},
		"cache_favorites":   {"title", "display_title", "favorited", "active", "updated_at"},
	}
	for table, want := range wantColumns {
		rows, err := db.Query(`PRAGMA table_info(` + table + `)`)
		if err != nil {
			t.Fatalf("table_info %s: %v", table, err)
		}
		have := map[string]bool{}
		for rows.Next() {
			var (
				cid, notNull, pk int
				name, ctype      string
				dflt             any
			)
			if err := rows.Scan(&cid, &name, &ctype, &notNull, &dflt, &pk); err != nil {
				rows.Close()
				t.Fatalf("table_info %s scan: %v", table, err)
			}
			have[name] = true
		}
		rows.Close()
		for _, column := range want {
			if !have[column] {
				t.Fatalf("%s is missing column %q: %v", table, column, have)
			}
		}
	}
}

// insertLegacyCacheDir writes a cache directory straight into the business
// database, reproducing the tables an installation upgrading from 2.4.11 has.
func insertLegacyCacheDir(t *testing.T, s *Store, uid int, shareID, folderID string, at time.Time, complete bool, entries []ShareCacheEntry) {
	t.Helper()
	ctx := context.Background()
	if _, err := s.db.ExecContext(ctx, `
INSERT INTO share_cache_dirs(uid, share_id, folder_id, fetched_at, complete, item_count)
VALUES(?,?,?,?,?,?)`, uid, shareID, folderID, at.UTC().Format(time.RFC3339Nano),
		cacheBool(complete), len(entries)); err != nil {
		t.Fatalf("insert legacy dir: %v", err)
	}
	for _, e := range entries {
		if _, err := s.db.ExecContext(ctx, `
INSERT INTO share_cache_entries(uid, share_id, file_id, parent_id, name, name_lower, kind,
  size, category, mime_type, modified_time, phase, restored, favorited)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			uid, shareID, e.ID, e.ParentID, e.Name, strings.ToLower(e.Name), e.Kind,
			e.Size, e.Category, e.MimeType, e.ModifiedTime, e.Phase,
			cacheBool(e.Restored), cacheBool(e.Favorited)); err != nil {
			t.Fatalf("insert legacy entry: %v", err)
		}
	}
}

func insertLegacyCacheState(t *testing.T, s *Store, uid int, shareID, title string) {
	t.Helper()
	if _, err := s.db.ExecContext(context.Background(), `
INSERT INTO share_cache_state(uid, share_id, title, owner, indexed_at, attempted_at,
  dirs, entries, truncated, error, error_kind)
VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
		uid, shareID, title, "owner", time.Now().UTC().Format(time.RFC3339Nano),
		time.Now().UTC().Format(time.RFC3339Nano), 1, 0, 0, "", ""); err != nil {
		t.Fatalf("insert legacy state: %v", err)
	}
}

func TestCacheDBReadFallsBackToLegacy(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	insertLegacyCacheDir(t, s, 1000, "VO1", "", at, true, []ShareCacheEntry{
		{ID: "old-1", ParentID: "", Name: "legacy.mp4", Kind: "drive#file"},
	})
	insertLegacyCacheState(t, s, 1000, "VO1", "Legacy Share")

	// The private database has no rows for this share yet: the read falls back.
	dir, rows, err := s.GetShareCacheDir(ctx, 1000, "VO1", "")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if !dir.Complete || len(rows) != 1 || rows[0].Name != "legacy.mp4" {
		t.Fatalf("dir=%+v rows=%+v", dir, rows)
	}
	dirs, err := s.ListShareCacheDirs(ctx, 1000, "VO1")
	if err != nil || len(dirs) != 1 || !dirs[0].Complete {
		t.Fatalf("dirs=%+v err=%v", dirs, err)
	}
	st, err := s.GetShareCacheState(ctx, 1000, "VO1")
	if err != nil || st.Title != "Legacy Share" {
		t.Fatalf("state=%+v err=%v", st, err)
	}
	states, err := s.ListShareCacheStates(ctx, 1000)
	if err != nil || len(states) != 1 {
		t.Fatalf("states=%+v err=%v", states, err)
	}
	ids, err := s.ListShareCacheShareIDs(ctx, 1000)
	if err != nil || len(ids) != 1 || ids[0] != "VO1" {
		t.Fatalf("ids=%v err=%v", ids, err)
	}
}

func TestCacheDBReadDoesNotMixDatabases(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	base := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	insertLegacyCacheDir(t, s, 1000, "VO1", "", base, true, []ShareCacheEntry{
		{ID: "old-1", ParentID: "", Name: "old.mp4", Kind: "drive#file"},
	})

	// A complete private snapshot wins outright.
	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "VO1", "", base.Add(time.Hour), true, []ShareCacheEntry{
		{ID: "new-1", ParentID: "", Name: "new.mp4", Kind: "drive#file"},
	}); err != nil {
		t.Fatalf("replace: %v", err)
	}
	_, rows, err := s.GetShareCacheDir(ctx, 1000, "VO1", "")
	if err != nil || len(rows) != 1 || rows[0].Name != "new.mp4" {
		t.Fatalf("complete new snapshot: rows=%+v err=%v", rows, err)
	}

	// A partial private snapshot is not a complete directory: the legacy
	// complete snapshot answers, and not one row of each.
	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "VO1", "", base.Add(2*time.Hour), false, []ShareCacheEntry{
		{ID: "partial-1", ParentID: "", Name: "partial.mp4", Kind: "drive#file"},
	}); err != nil {
		t.Fatalf("replace partial: %v", err)
	}
	dir, rows, err := s.GetShareCacheDir(ctx, 1000, "VO1", "")
	if err != nil || !dir.Complete || len(rows) != 1 || rows[0].Name != "old.mp4" {
		t.Fatalf("partial new snapshot: dir=%+v rows=%+v err=%v", dir, rows, err)
	}
	if got := s.CacheDBPath(); got == "" {
		t.Fatal("cache split unexpectedly disabled")
	}
}

func TestCacheDBOffUsesLegacyTables(t *testing.T) {
	t.Setenv(cacheDBEnv, "off")
	s, dir := newStore(t)
	if s.CacheEnabled() || s.CacheDBPath() != "" {
		t.Fatalf("cache enabled with %s=off: enabled=%v path=%q", cacheDBEnv, s.CacheEnabled(), s.CacheDBPath())
	}
	if _, err := os.Stat(filepath.Join(dir, cachePathBackup)); !os.IsNotExist(err) {
		t.Fatalf("%s exists with the split disabled: %v", cachePathBackup, err)
	}
	ctx := context.Background()
	at := time.Now()
	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "VO1", "", at, true, []ShareCacheEntry{
		{ID: "f1", ParentID: "", Name: "a.mp4", Kind: "drive#file"},
	}); err != nil {
		t.Fatalf("replace: %v", err)
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM share_cache_dirs`).Scan(&n); err != nil {
		t.Fatalf("count legacy: %v", err)
	}
	if n != 1 {
		t.Fatalf("legacy rows = %d, want 1", n)
	}
	if _, rows, err := s.GetShareCacheDir(ctx, 1000, "VO1", ""); err != nil || len(rows) != 1 {
		t.Fatalf("read back: rows=%d err=%v", len(rows), err)
	}
}

func TestCacheDBWritesStayOutOfBusinessDB(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "VO1", "", at, true, []ShareCacheEntry{
		{ID: "f1", ParentID: "", Name: "a.mp4", Kind: "drive#file"},
		{ID: "d1", ParentID: "", Name: "Sub", Kind: "drive#folder"},
	}); err != nil {
		t.Fatalf("replace: %v", err)
	}
	if err := s.PutShareCacheState(ctx, 1000, ShareCacheState{
		ShareID: "VO1", Title: "Share", IndexedAt: at.Format(time.RFC3339Nano), AttemptedAt: at.Format(time.RFC3339Nano),
	}); err != nil {
		t.Fatalf("put state: %v", err)
	}

	// The cache database holds the rows.
	cache := cacheDBForTest(t, s)
	for table, want := range map[string]int{"share_cache_dirs": 1, "share_cache_entries": 2, "share_cache_state": 1} {
		var n int
		if err := cache.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
			t.Fatalf("count cache %s: %v", table, err)
		}
		if n != want {
			t.Fatalf("cache %s rows = %d, want %d", table, n, want)
		}
	}

	// The business database stays untouched.
	for _, table := range []string{"share_cache_dirs", "share_cache_entries", "share_cache_state"} {
		var n int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
			t.Fatalf("count legacy %s: %v", table, err)
		}
		if n != 0 {
			t.Fatalf("legacy %s has %d rows, want 0", table, n)
		}
	}
}
