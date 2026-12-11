package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func waitForLegacyCleanup(t *testing.T, s *Store) LegacyCacheCleanupStatus {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		status, ok := s.LegacyCacheCleanupStatus(context.Background())
		if !ok {
			t.Fatal("cache split reports disabled")
		}
		if !status.Running && status.Cleaned {
			return status
		}
		if time.Now().After(deadline) {
			t.Fatalf("legacy cleanup did not finish: %+v", status)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func legacyRowCount(t *testing.T, s *Store) int64 {
	t.Helper()
	var n int64
	if err := s.db.QueryRow(`
SELECT (SELECT COUNT(*) FROM share_cache_dirs)
     + (SELECT COUNT(*) FROM share_cache_entries)
     + (SELECT COUNT(*) FROM share_cache_state)`).Scan(&n); err != nil {
		t.Fatalf("count legacy rows: %v", err)
	}
	return n
}

// The cleanup drops the rows but keeps the tables: PIKPAK_CACHE_DB=off and the
// rollback read path query those table names, so a DROP would make them fail.
func TestLegacyCacheCleanupRemovesRowsButKeepsTables(t *testing.T) {
	s, dir := newStore(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	seedLegacyShare(t, s, 1000, "VO1", 2, 2500, at)
	if err := s.migrateLegacyCache(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	before, ok := s.LegacyCacheCleanupStatus(ctx)
	if !ok {
		t.Fatal("cache split reports disabled")
	}
	if before.Cleaned || before.Running || before.Rows != 5003 || before.ReclaimableBytes <= 0 {
		t.Fatalf("before cleanup = %+v, want 5003 rows (2 dirs + 5000 entries + 1 state) and a positive estimate", before)
	}
	if err := s.StartLegacyCacheCleanup(); err != nil {
		t.Fatalf("start cleanup: %v", err)
	}
	done := waitForLegacyCleanup(t, s)
	if done.Rows != 0 || !done.Cleaned || done.Running || done.LastError != "" {
		t.Fatalf("after cleanup = %+v", done)
	}
	if done.FreedBytes < 0 {
		t.Fatalf("freed bytes = %d", done.FreedBytes)
	}

	if n := legacyRowCount(t, s); n != 0 {
		t.Fatalf("legacy rows = %d, want 0", n)
	}
	for _, table := range []string{"share_cache_dirs", "share_cache_entries", "share_cache_state"} {
		var n int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&n); err != nil {
			t.Fatalf("lookup %s: %v", table, err)
		}
		if n != 1 {
			t.Fatalf("legacy table %s was dropped", table)
		}
	}
	// The private cache is untouched.
	if got := cacheRowCount(t, s, "share_cache_entries"); got != 5000 {
		t.Fatalf("cache entries = %d, want 5000", got)
	}

	// Idempotent: a second click succeeds without doing anything.
	if err := s.StartLegacyCacheCleanup(); err != nil {
		t.Fatalf("second cleanup: %v", err)
	}
	if again, _ := s.LegacyCacheCleanupStatus(ctx); !again.Cleaned || again.Rows != 0 || again.Running {
		t.Fatalf("second status = %+v", again)
	}

	// PIKPAK_CACHE_DB=off still reads the (now empty) legacy tables without
	// error, which is why the tables must survive.
	t.Setenv(cacheDBEnv, "off")
	off, err := Open(filepath.Join(dir, "pikpak.db"), filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatalf("open with split disabled: %v", err)
	}
	defer func() { _ = off.Close() }()
	if _, _, err := off.GetShareCacheDir(ctx, 1000, "VO1", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("off read = %v, want ErrNotFound", err)
	}
	if _, _, _, _, err := off.SearchShareCache(ctx, 1000, "", "", "file", 10); err != nil {
		t.Fatalf("off search: %v", err)
	}
}

func TestLegacyCacheCleanupRejectsDisabledSplit(t *testing.T) {
	t.Setenv(cacheDBEnv, "off")
	s, _ := newStore(t)
	ctx := context.Background()
	if _, ok := s.LegacyCacheCleanupStatus(ctx); ok {
		t.Fatal("cleanup status reports enabled with the split disabled")
	}
	if err := s.StartLegacyCacheCleanup(); !errors.Is(err, ErrCacheDisabled) {
		t.Fatalf("start = %v, want ErrCacheDisabled", err)
	}
}

func TestLegacyCacheCleanupRequiresFinishedMigration(t *testing.T) {
	s, _ := newStore(t)
	seedLegacyShare(t, s, 1000, "VO1", 1, 10, time.Now())
	if err := s.StartLegacyCacheCleanup(); !errors.Is(err, ErrCacheMigrationIncomplete) {
		t.Fatalf("start = %v, want ErrCacheMigrationIncomplete", err)
	}
}
