package store

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestCountShareCacheReadsMaintainedAggregates is the PR-3 replacement for the
// PR-1 full-scan control test. With the split cache enabled the status totals
// come from share_cache_state.dirs/entries, maintained in the same transaction
// as every swap. A row inserted behind the store's back proves the difference:
// COUNT(*) would see it, the maintained aggregate does not.
func TestCountShareCacheReadsMaintainedAggregates(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()

	const (
		uid  = 1000
		dirs = 20
		rows = 1000
	)
	if err := s.PutShareCacheState(ctx, uid, ShareCacheState{ShareID: "S1"}); err != nil {
		t.Fatalf("seed state: %v", err)
	}
	for d := 0; d < dirs; d++ {
		folderID := fmt.Sprintf("d-%02d", d)
		entries := make([]ShareCacheEntry, 0, rows)
		for i := 0; i < rows; i++ {
			entries = append(entries, ShareCacheEntry{
				ID:       fmt.Sprintf("f-%02d-%04d", d, i),
				ParentID: folderID,
				Name:     fmt.Sprintf("name-%04d.bin", i),
				Kind:     "drive#file",
			})
		}
		if _, err := s.ReplaceShareCacheDir(ctx, uid, "S1", folderID, time.Now(), true, entries); err != nil {
			t.Fatalf("seed dir %s: %v", folderID, err)
		}
	}
	if _, err := s.cache.write.ExecContext(ctx, `
INSERT INTO share_cache_entries(uid, share_id, file_id, parent_id, name, name_lower, kind)
VALUES(?, 'S1', 'ghost', 'd-00', 'ghost.bin', 'ghost.bin', 'drive#file')`, uid); err != nil {
		t.Fatalf("insert ghost: %v", err)
	}

	shares, gotDirs, gotEntries, err := s.CountShareCache(ctx, uid)
	if err != nil {
		t.Fatalf("count: %v", err)
	}
	if shares != 0 || gotDirs != dirs || gotEntries != dirs*rows {
		t.Fatalf("count = shares %d dirs %d entries %d, want 0/%d/%d",
			shares, gotDirs, gotEntries, dirs, dirs*rows)
	}
	// The query must not walk share_cache_entries; add a plan check so a later
	// refactor cannot quietly reinstate the scan.
	rowsPlan, err := s.cache.read.QueryContext(ctx, `EXPLAIN QUERY PLAN
SELECT
  (SELECT COUNT(*) FROM share_cache_state WHERE uid = ? AND indexed_at <> ''),
  COALESCE((SELECT SUM(dirs) FROM share_cache_state WHERE uid = ?), 0),
  COALESCE((SELECT SUM(entries) FROM share_cache_state WHERE uid = ?), 0)`, uid, uid, uid)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	defer rowsPlan.Close()
	for rowsPlan.Next() {
		var id, parent, notused int
		var detail string
		if err := rowsPlan.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatalf("plan scan: %v", err)
		}
		if strings.HasPrefix(detail, "SCAN share_cache_entries") {
			t.Fatalf("status totals still scan the entry table:\n%s", detail)
		}
	}
}

// newBenchStore is newStore for benchmarks (newStore takes *testing.T).
func newBenchStore(b *testing.B) *Store {
	b.Helper()
	dir := b.TempDir()
	s, err := Open(filepath.Join(dir, "pikpak.db"), filepath.Join(dir, "secret.key"))
	if err != nil {
		b.Fatalf("open: %v", err)
	}
	b.Cleanup(func() { _ = s.Close() })
	return s
}

// BenchmarkCountShareCache records what one status poll's three-table COUNT
// costs at 20k cached rows. The 500k version lives in `make cache-bench`.
func BenchmarkCountShareCache(b *testing.B) {
	s := newBenchStore(b)
	ctx := context.Background()
	const (
		uid  = 1000
		dirs = 20
		rows = 1000
	)
	if err := s.PutShareCacheState(ctx, uid, ShareCacheState{ShareID: "S1"}); err != nil {
		b.Fatalf("seed state: %v", err)
	}
	for d := 0; d < dirs; d++ {
		folderID := fmt.Sprintf("d-%02d", d)
		entries := make([]ShareCacheEntry, 0, rows)
		for i := 0; i < rows; i++ {
			entries = append(entries, ShareCacheEntry{
				ID:       fmt.Sprintf("f-%02d-%04d", d, i),
				ParentID: folderID,
				Name:     fmt.Sprintf("name-%04d.bin", i),
				Kind:     "drive#file",
			})
		}
		if _, err := s.ReplaceShareCacheDir(ctx, uid, "S1", folderID, time.Now(), true, entries); err != nil {
			b.Fatalf("seed: %v", err)
		}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, _, err := s.CountShareCache(ctx, uid); err != nil {
			b.Fatal(err)
		}
	}
}
